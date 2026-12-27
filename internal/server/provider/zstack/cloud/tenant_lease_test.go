package cloud

import (
	"errors"
	"net/http"
	"testing"

	"aiseed.ai/aiseed/internal/server/provider"
	"aiseed.ai/aiseed/internal/server/store"
	cloudstore "aiseed.ai/aiseed/internal/server/store/zstack/cloud"
)

func TestCloudLeaseRequiresDeploymentBeforeInstanceExists(t *testing.T) {
	st, svc, f := newCloudRuntimeFixture(t)
	req := provider.InferenceNodeCreateRequest{NodeUUID: "cloud-node", InstanceUUID: "unowned", GPUIndexes: []int{0}}
	if err := svc.BeforeCreate(t.Context(), req); !errors.Is(err, store.ErrTenantContextRequired) {
		t.Errorf("missing deployment: %v", err)
	}
	leases, err := cloudstore.New(st.DB()).CloudResourceLeasesForInstance(req.InstanceUUID)
	if err != nil || len(leases) != 0 || f.writes.Load() != 0 {
		t.Fatalf("leases=%+v writes=%d err=%v", leases, f.writes.Load(), err)
	}
}

func TestCloudLeaseSharesDeploymentQuotaAndRejectsExcess(t *testing.T) {
	st, svc, f := newCloudRuntimeFixture(t)
	var tenant store.Tenant
	if err := st.DB().Where("slug = ?", "default").First(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.SetTenantQuota(tenant.ID, store.QuotaGPUCards, 1, 1); err != nil {
		t.Fatal(err)
	}
	req := provider.InferenceNodeCreateRequest{DeploymentID: f.deploymentID, NodeUUID: "cloud-node", InstanceUUID: "first", GPUIndexes: []int{0}}
	if err := svc.BeforeCreate(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	lease, err := cloudstore.New(st.DB()).CloudResourceLeaseByOperation("first/0")
	if err != nil || lease.TenantID != tenant.ID || lease.DeploymentID != f.deploymentID {
		t.Fatalf("lease=%+v err=%v", lease, err)
	}
	other := req
	other.InstanceUUID = "second"
	var exceeded *store.QuotaExceededError
	if err := svc.BeforeCreate(t.Context(), other); !errors.As(err, &exceeded) {
		t.Fatalf("extra lease=%v", err)
	}
	if _, err := cloudstore.New(st.DB()).CloudResourceLeaseByOperation("second/0"); !errors.Is(err, cloudstore.ErrNotFound) {
		t.Fatalf("extra lease persisted: %v", err)
	}
	if f.writes.Load() != 1 {
		t.Fatal("extra provider mutation")
	}
	if err := svc.OnCreateFailed(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	f.reserveFailureStatus.Store(http.StatusBadRequest)
	if err := svc.BeforeCreate(t.Context(), other); err == nil {
		t.Fatal("expected rejection")
	}
	_, usage, err := st.TenantQuota(tenant.ID, store.QuotaGPUCards)
	if err != nil || usage.Running != 1 || usage.Reserved != 0 {
		t.Fatalf("usage=%+v err=%v", usage, err)
	}
}

func TestCloudLeaseRejectsStaleCleanupAndLostOwnership(t *testing.T) {
	for _, kind := range []string{"different-deployment", "provider-owner-changed", "already-released", "late-confirmation"} {
		t.Run(kind, func(t *testing.T) {
			st, svc, f := newCloudRuntimeFixture(t)
			req := provider.InferenceNodeCreateRequest{DeploymentID: f.deploymentID, NodeUUID: "cloud-node", InstanceUUID: "original", GPUIndexes: []int{0}}
			if err := svc.BeforeCreate(t.Context(), req); err != nil {
				t.Fatal(err)
			}
			ledger := cloudstore.New(st.DB())
			lease, err := ledger.CloudResourceLeaseByOperation("original/0")
			if err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "different-deployment":
				req.DeploymentID++
			case "provider-owner-changed":
				f.description.Store("provider operator")
			case "already-released":
				f.gpu.Store(false)
				f.description.Store("operator restored")
			case "late-confirmation":
				if err := svc.OnCreateFailed(t.Context(), req); err != nil {
					t.Fatal(err)
				}
				if err := ledger.SetCloudResourceLeaseState(lease.ID, cloudstore.CloudLeaseReserved, "confirmed_reserved"); !errors.Is(err, cloudstore.ErrCloudConflict) {
					t.Fatalf("late confirmation: %v", err)
				}
			}
			if kind != "late-confirmation" {
				err = svc.OnCreateFailed(t.Context(), req)
				if kind == "already-released" && err != nil {
					t.Fatal(err)
				}
				if kind != "already-released" && err == nil {
					t.Error("accepted cleanup after ownership changed")
				}
				if f.writes.Load() != 1 {
					t.Fatalf("unexpected physical change: %d writes", f.writes.Load())
				}
			}
			row, err := ledger.CloudResourceLeaseByID(lease.ID)
			released := kind == "already-released" || kind == "late-confirmation"
			if err != nil || (row.State == cloudstore.CloudLeaseReleased) != released {
				t.Fatalf("lease=%+v err=%v", row, err)
			}
		})
	}
}
