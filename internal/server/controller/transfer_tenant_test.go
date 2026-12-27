package controller

import (
	"context"
	"errors"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/internal/server/netplan"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestTransferWorkerRequiresTenant(t *testing.T) {
	f := newStorageControllerFixture(t)
	ref := store.FileRef{ModelID: f.model.ID, NodeID: f.node.ID}
	_, err := f.c.modelForDeployment(nil, f.model.ID)
	if !errors.Is(err, store.ErrTenantContextRequired) {
		t.Errorf("unowned deployment: %v", err)
	}
	if _, err := f.c.Transfers().CopyForTenant(t.Context(), 0, f.model.ID, ref, ref, -1); !errors.Is(err, store.ErrTenantContextRequired) {
		t.Errorf("copy %v", err)
	}
	if _, err := f.c.Transfers().CancelForTenant(t.Context(), 0, f.model.ID, f.node.UUID); !errors.Is(err, store.ErrTenantContextRequired) {
		t.Errorf("cancel %v", err)
	}
	if err := f.c.RetryCacheCopy(t.Context(), 0, ref); !errors.Is(err, store.ErrTenantContextRequired) {
		t.Errorf("retry %v", err)
	}
	if len(f.hub.calls) != 0 {
		t.Fatalf("unscoped calls %v", f.hub.calls)
	}
}

func TestCacheCopyWorkerRefusesClaimWithoutTenant(t *testing.T) {
	f := newStorageControllerFixture(t)
	ref := store.FileRef{ModelID: f.model.ID, NodeID: f.node.ID, StorageID: f.cached.ID}
	if _, err := f.st.PrepareModelCopy(ref, "model"); err != nil {
		t.Fatal(err)
	}
	dep := f.deployment(t, f.cached)
	f.c.cacheCopies.claim(dep.ID, ref)
	if err := f.c.withdrawCacheCopies(t.Context(), dep.ID); !errors.Is(err, store.ErrTenantContextRequired) {
		t.Fatalf("unscoped cache claim was processed: %v", err)
	}
	if len(f.hub.calls) != 0 {
		t.Fatalf("unscoped cache claim made agent calls: %v", f.hub.calls)
	}
}

func TestTransferRejectsRevokedPeerBeforeCopy(t *testing.T) {
	st, m, src, dst, _ := setupModelSyncController(t)
	for _, n := range []*store.Node{src, dst} {
		grantTestNodeForTenant(t, st, n.ID, m.TenantID)
	}
	hub := &modelSyncHub{online: map[string]bool{src.UUID: true, dst.UUID: true}}
	c := New(st, hub, nil)
	peers, err := c.peerSourcesForTenant(m.ID, dst.ID, src.ID, m.TenantID)
	if err != nil || len(peers) != 1 {
		t.Fatalf("granted peers: %v %v", peers, err)
	}
	if err := st.RevokeTenantResource(m.TenantID, src.ID, store.ResourceTypeNode); err != nil {
		t.Fatal(err)
	}
	peers, err = c.peerSourcesForTenant(m.ID, dst.ID, src.ID, m.TenantID)
	if err != nil || len(peers) != 0 {
		t.Errorf("revoked source: %v %v", peers, err)
	}
}

func TestDownloadWithdrawalRejectsForeignFileEvenAfterDelete(t *testing.T) {
	f := newStorageControllerFixture(t)
	other, err := f.st.CreateTenant("other-download", "Other", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	dep, err := f.st.CreateDeployment(&store.Deployment{TenantID: other.ID, Name: "other-dep", ServedName: "other-dep", State: store.DeployStopped})
	if err != nil {
		t.Fatal(err)
	}
	row, err := f.st.PrepareModelDownload(store.FileRef{ModelID: f.model.ID, NodeID: f.node.ID}, "model")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.DB().Model(row).Update("download_deployment_id", dep.ID).Error; err != nil {
		t.Fatal(err)
	}
	for _, deleted := range []bool{false, true} {
		if deleted {
			if err := f.st.DeleteDeployment(dep.ID); err != nil {
				t.Fatal(err)
			}
		}
		err := f.c.withdrawDeploymentDownloads(t.Context(), dep.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			t.Fatal(err)
		}
		current, err := f.st.ModelFileByID(row.ID)
		if err != nil || current.State != proto.MFPending || current.TransferID != row.TransferID || len(f.hub.updates) != 0 {
			t.Fatalf("deleted=%v changed foreign download: %+v %v", deleted, current, err)
		}
	}
}

func TestCopyRequiresUseOnStorageAndWriter(t *testing.T) {
	f := newStorageControllerFixture(t)
	tenant := f.model.TenantID
	f.ready(t, f.node, proto.StorageStatus{ID: f.nfs.ID, State: proto.StorageStateReady, Writable: true, Path: "/mnt/target"})
	local := f.st.DefaultLocalStorageID()
	src := store.FileRef{ModelID: f.model.ID, StorageID: local, NodeID: f.node.ID}
	_, err := f.st.UpsertModelFile(&store.ModelFile{ModelID: src.ModelID, StorageID: local, NodeID: src.NodeID, State: proto.MFPresent, Path: "model"})
	if err != nil {
		t.Fatal(err)
	}
	grantTestNodeForTenant(t, f.st, f.node.ID, tenant)
	for _, readOnly := range []bool{true, false} {
		actions := []string{store.GrantActionRead}
		if !readOnly {
			actions = append(actions, store.GrantActionUse)
			if err := f.st.RevokeTenantResource(tenant, f.node.ID, store.ResourceTypeNode); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := f.st.GrantTenantResource(tenant, f.nfs.ID, 0, store.ResourceTypeStorage, actions, time.Time{}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := f.c.Transfers().CopyForTenant(t.Context(), tenant, src.ModelID, src, store.FileRef{StorageID: f.nfs.ID}, -1); err == nil {
			t.Errorf("readOnly=%v: unauthorized write", readOnly)
		}
		if _, err := f.st.ModelFileAt(store.FileRef{ModelID: src.ModelID, StorageID: f.nfs.ID}); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("unauthorized intent persisted: %v", err)
		}
	}
}

func TestPeerCopyRechecksTargetGrantBeforeEachAttempt(t *testing.T) {
	for _, duringRetry := range []bool{false, true} {
		name := "before_first_attempt"
		if duringRetry {
			name = "before_relay_retry"
		}
		t.Run(name, func(t *testing.T) {
			st, model, src, dst, file := setupModelSyncController(t)
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			hub := &modelSyncHub{online: map[string]bool{src.UUID: true, dst.UUID: true}}
			hub.copyFn = func(_ context.Context, req proto.ModelSyncCopyRequest) (proto.ModelSyncCopyResult, error) {
				if hub.requestCount() == 1 && duringRetry {
					if err := st.RevokeTenantResource(model.TenantID, dst.ID, store.ResourceTypeNode); err != nil {
						t.Fatal(err)
					}
					return proto.ModelSyncCopyResult{}, messages.PeerRelayBusy()
				}
				return proto.ModelSyncCopyResult{TransferID: req.TransferID}, nil
			}
			c := New(st, hub, nil)
			key := store.ModelFileKey(file.ID)
			run := &modelSyncRun{tenantID: model.TenantID, transferID: "tenant-owned-transfer", cancel: func() {}}
			if err := st.BeginModelSync(refOf(file), src.ID, run.transferID, 12); err != nil {
				t.Fatal(err)
			}
			c.syncs.mu.Lock()
			c.syncs.put(key, run)
			c.syncs.mu.Unlock()
			if !duringRetry {
				if err := st.RevokeTenantResource(model.TenantID, dst.ID, store.ResourceTypeNode); err != nil {
					t.Fatal(err)
				}
			}
			_, err := c.copyModelWithRelayRetry(ctx, key, run, peerSource{node: src, path: "/models/Qwen3", sizeBytes: 12}, dst, file, netplan.StoragePath{})
			want := 0
			if duringRetry {
				want = 1
			}
			if err == nil || hub.requestCount() != want {
				t.Fatalf("revoked target: err=%v, requests=%d want=%d", err, hub.requestCount(), want)
			}
		})
	}
}
