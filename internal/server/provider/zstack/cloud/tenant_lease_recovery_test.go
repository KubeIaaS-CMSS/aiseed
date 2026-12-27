package cloud

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/server/provider"
	"aiseed.ai/aiseed/internal/server/provider/zstack/cloud/resourceclaim"
	"aiseed.ai/aiseed/internal/server/store"
	cloudstore "aiseed.ai/aiseed/internal/server/store/zstack/cloud"
)

func TestCloudPendingConfirmationRollsBackQuotaWithMarker(t *testing.T) {
	st, svc, f := newCloudRuntimeFixture(t)
	req := provider.InferenceNodeCreateRequest{DeploymentID: f.deploymentID, NodeUUID: "cloud-node", InstanceUUID: "atomic-owner", GPUIndexes: []int{0}}
	f.reserveFailureStatus.Store(http.StatusGatewayTimeout)
	f.reserveBeforeTimeout.Store(true)
	if err := svc.BeforeCreate(t.Context(), req); err == nil {
		t.Fatal("expected interrupted reservation")
	}
	ledger := cloudstore.New(st.DB())
	lease, err := ledger.CloudResourceLeaseByOperation("atomic-owner/0")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ReleaseTenantReservations(lease.TenantID, "deployment", req.DeploymentID); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Exec("CREATE TEMP TRIGGER fail_lease_confirmation BEFORE UPDATE OF state ON cloud_resource_leases WHEN NEW.state = 'reserved' BEGIN SELECT RAISE(ABORT, 'injected_confirmation_failure'); END").Error; err != nil {
		t.Fatal(err)
	}
	if err := st.ConfirmCloudGPUReservation(*lease); err == nil || !strings.Contains(err.Error(), "injected_confirmation_failure") {
		t.Fatalf("injected failure: %v", err)
	}
	row, err := ledger.CloudResourceLeaseByID(lease.ID)
	if err != nil || row.State != cloudstore.CloudLeaseReservePending {
		t.Fatalf("marker escaped rollback: %+v %v", row, err)
	}
	_, usage, err := st.TenantQuota(lease.TenantID, store.QuotaGPUCards)
	if err != nil || usage.Running != 0 || usage.Reserved != 0 {
		t.Fatalf("quota escaped rollback: %+v %v", usage, err)
	}
	if err := st.DB().Exec("DROP TRIGGER fail_lease_confirmation").Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := st.ConfirmCloudGPUReservation(*lease); err != nil {
			t.Fatalf("confirmation %d: %v", i, err)
		}
	}
	row, err = ledger.CloudResourceLeaseByID(lease.ID)
	if err != nil || row.State != cloudstore.CloudLeaseReserved {
		t.Fatalf("confirmation missing: %+v %v", row, err)
	}
	_, usage, err = st.TenantQuota(lease.TenantID, store.QuotaGPUCards)
	if err != nil || usage.Running != 1 || usage.Reserved != 0 || f.writes.Load() != 1 {
		t.Fatalf("duplicate recovery: usage=%+v err=%v writes=%d", usage, err, f.writes.Load())
	}
}

func TestCloudPendingCleanupPreservesForeignDisabledDevice(t *testing.T) {
	st, svc, f := newCloudRuntimeFixture(t)
	req := provider.InferenceNodeCreateRequest{DeploymentID: f.deploymentID, NodeUUID: "cloud-node", InstanceUUID: "foreign-cleanup", GPUIndexes: []int{0}}
	f.reserveFailureStatus.Store(http.StatusGatewayTimeout)
	f.reserveBeforeTimeout.Store(true)
	if err := svc.BeforeCreate(t.Context(), req); err == nil {
		t.Fatal("expected interrupted reservation")
	}
	f.reserveFailureStatus.Store(0)
	f.description.Store("provider operator owns this device")
	if err := svc.OnCreateFailed(t.Context(), req); err == nil {
		t.Fatal("foreign owner was released")
	}
	row, err := cloudstore.New(st.DB()).CloudResourceLeaseByOperation("foreign-cleanup/0")
	if err != nil || row.State != cloudstore.CloudLeaseReleasePending || !f.gpu.Load() || f.writes.Load() != 1 || f.description.Load().(string) != "provider operator owns this device" {
		t.Fatalf("foreign device changed: %+v %v writes=%d", row, err, f.writes.Load())
	}
}

func TestCloudPendingCleanupAfterAuthorityRevoked(t *testing.T) {
	for _, kind := range []string{"revoked_node", "suspended_tenant", "deleting_deployment"} {
		for _, applied := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/applied=%v", kind, applied), func(t *testing.T) {
				st, svc, f := newCloudRuntimeFixture(t)
				req := provider.InferenceNodeCreateRequest{DeploymentID: f.deploymentID, NodeUUID: "cloud-node", InstanceUUID: "cleanup-owner", GPUIndexes: []int{0}}
				f.reserveFailureStatus.Store(http.StatusGatewayTimeout)
				f.reserveBeforeTimeout.Store(applied)
				if err := svc.BeforeCreate(t.Context(), req); err == nil {
					t.Fatal("expected interrupted reservation")
				}
				ledger := cloudstore.New(st.DB())
				lease, err := ledger.CloudResourceLeaseByOperation("cleanup-owner/0")
				if err != nil {
					t.Fatal(err)
				}
				switch kind {
				case "revoked_node":
					node, err := st.NodeByUUID(req.NodeUUID)
					if err != nil {
						t.Fatal(err)
					}
					if err := st.RevokeTenantResource(lease.TenantID, node.ID, store.ResourceTypeNode); err != nil {
						t.Fatal(err)
					}
				case "suspended_tenant":
					if err := st.UpdateTenantStatus(lease.TenantID, store.TenantStatusSuspended, 0); err != nil {
						t.Fatal(err)
					}
				case "deleting_deployment":
					if err := st.DB().Model(&store.Deployment{}).Where("id = ?", req.DeploymentID).Update("desired_state", store.DeployDeleting).Error; err != nil {
						t.Fatal(err)
					}
				}
				f.reserveFailureStatus.Store(0)
				for i := 0; i < 2; i++ {
					if err := svc.OnCreateFailed(t.Context(), req); err != nil {
						t.Fatalf("cleanup %d: %v", i, err)
					}
				}
				row, err := ledger.CloudResourceLeaseByID(lease.ID)
				wantWrites := int64(1)
				if applied {
					wantWrites++
				}
				if err != nil || row.State != cloudstore.CloudLeaseReleased || f.gpu.Load() || f.writes.Load() != wantWrites {
					t.Fatalf("cleanup leaked lease=%+v err=%v disabled=%v writes=%d", row, err, f.gpu.Load(), f.writes.Load())
				}
			})
		}
	}
}

func TestCloudPendingRetryDoesNotTakeOverForeignDisabledDevice(t *testing.T) {
	st, svc, f := newCloudRuntimeFixture(t)
	req := provider.InferenceNodeCreateRequest{DeploymentID: f.deploymentID, NodeUUID: "cloud-node", InstanceUUID: "foreign-owner", GPUIndexes: []int{0}}
	f.reserveFailureStatus.Store(http.StatusGatewayTimeout)
	f.reserveBeforeTimeout.Store(true)
	if err := svc.BeforeCreate(t.Context(), req); err == nil {
		t.Fatal("expected interrupted reservation")
	}
	f.description.Store("provider operator owns this GPU")
	f.reserveFailureStatus.Store(0)
	if err := svc.BeforeCreate(t.Context(), req); err == nil {
		t.Error("pending retry took over a foreign disabled device")
	}
	row, err := cloudstore.New(st.DB()).CloudResourceLeaseByOperation("foreign-owner/0")
	if err != nil || row.State != cloudstore.CloudLeaseReservePending || f.writes.Load() != 1 || f.description.Load().(string) != "provider operator owns this GPU" {
		t.Fatalf("foreign GPU changed: lease=%+v err=%v writes=%d description=%v", row, err, f.writes.Load(), f.description.Load())
	}
}

func TestCloudPendingRecoveryRevalidatesTenantAndGrant(t *testing.T) {
	for _, kind := range []string{"foreign_tenant", "deleted_owner", "revoked_node", "suspended_tenant", "foreign_host"} {
		t.Run(kind, func(t *testing.T) {
			st, svc, f := newCloudRuntimeFixture(t)
			req := provider.InferenceNodeCreateRequest{DeploymentID: f.deploymentID, NodeUUID: "cloud-node", InstanceUUID: "recovery-owner", GPUIndexes: []int{0}}
			f.reserveFailureStatus.Store(http.StatusGatewayTimeout)
			f.reserveBeforeTimeout.Store(true)
			if err := svc.BeforeCreate(t.Context(), req); err == nil {
				t.Fatal("expected interrupted reservation")
			}
			ledger := cloudstore.New(st.DB())
			lease, err := ledger.CloudResourceLeaseByOperation("recovery-owner/0")
			if err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "foreign_tenant":
				other, err := st.CreateTenant("other-recovery", "Other", 0, 0)
				if err != nil {
					t.Fatal(err)
				}
				if err := st.DB().Model(&cloudstore.CloudResourceLease{}).Where("id = ?", lease.ID).Update("tenant_id", other.ID).Error; err != nil {
					t.Fatal(err)
				}
			case "deleted_owner":
				if err := st.DB().Model(&store.Deployment{}).Where("id = ?", req.DeploymentID).Update("desired_state", store.DeployDeleting).Error; err != nil {
					t.Fatal(err)
				}
			case "revoked_node":
				node, err := st.NodeByUUID(req.NodeUUID)
				if err != nil {
					t.Fatal(err)
				}
				if err := st.RevokeTenantResource(lease.TenantID, node.ID, store.ResourceTypeNode); err != nil {
					t.Fatal(err)
				}
			case "suspended_tenant":
				if err := st.UpdateTenantStatus(lease.TenantID, store.TenantStatusSuspended, 0); err != nil {
					t.Fatal(err)
				}
			case "foreign_host":
				if err := st.DB().Model(&cloudstore.CloudResourceLease{}).Where("id = ?", lease.ID).Update("cloud_host_id", lease.CloudHostID+100).Error; err != nil {
					t.Fatal(err)
				}
			}
			if err := resourceclaim.New(st, svc).ReconcileCloudResourceLeases(t.Context()); err != nil {
				t.Fatal(err)
			}
			row, err := ledger.CloudResourceLeaseByID(lease.ID)
			if err != nil || row.State != cloudstore.CloudLeaseReservePending || f.writes.Load() != 1 {
				t.Fatalf("invalid owner promoted: %+v %v writes=%d", row, err, f.writes.Load())
			}
		})
	}
}
