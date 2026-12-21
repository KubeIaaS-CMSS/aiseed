package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestDirectoryDeletionDiscoveryRetriesAfterQueryFailure(t *testing.T) {
	f := newStorageControllerFixture(t)
	row := cacheFile(t, f, "recover-adopted", 12, false)
	if err := f.st.DB().Model(row).Updates(map[string]any{"acquisition": proto.ModelAcquireRegistered, "state": proto.MFDeleting, "transfer_id": "pending"}).Error; err != nil {
		t.Fatal(err)
	}
	injected := errors.New("temporary discovery query failure")
	fail := true
	const callback = "test:directory-discovery-error"
	if err := f.st.DB().Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if fail && tx.Statement.Table == "model_files" {
			fail = false
			tx.AddError(injected)
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.st.DB().Callback().Query().Remove(callback) })
	restarted := New(f.st, f.hub, f.c.log)
	before := time.Now()
	if err := restarted.cacheWork(t.Context(), "recover-directories"); !errors.Is(err, injected) {
		t.Fatalf("discovery error=%v", err)
	}
	at, queued := restarted.cacheQ.pending["recover-directories"]
	if !queued || at.Before(before.Add(restarted.retryBackoff)) {
		t.Fatalf("failed discovery not scheduled with backoff: queued=%v at=%v", queued, at)
	}
	delete(restarted.cacheQ.pending, "recover-directories")
	if err := restarted.cacheWork(t.Context(), "recover-directories"); err != nil {
		t.Fatal(err)
	}
	if _, queued := restarted.cacheQ.pending[fmt.Sprintf("directory/%d", row.ID)]; !queued {
		t.Fatal("retry did not discover persisted deletion")
	}
	if _, queued := restarted.cacheQ.pending["recover-directories"]; queued {
		t.Fatal("successful discovery keeps scanning")
	}
}

type directoryRecoveryHub struct {
	*storageHub
	fail  bool
	calls int
	token string
	node  string
}

func (h *directoryRecoveryHub) CallNode(_ context.Context, node, method string, params any) (json.RawMessage, error) {
	h.calls++
	if method != proto.RPCStorageDirectoryRemove {
		return nil, fmt.Errorf("unexpected method %s", method)
	}
	p := params.(proto.DirectoryRemoveParams)
	if p.DeletionID != h.token || node != h.node {
		return nil, fmt.Errorf("changed durable identity: %+v node=%s", p, node)
	}
	if h.fail {
		return nil, context.DeadlineExceeded
	}
	return json.Marshal(proto.DirectoryRemoveResult{StorageID: p.StorageID, RelPath: p.RelPath, Path: p.Path, DeletionID: p.DeletionID, Removed: true})
}

func TestDirectoryDeletionRecoversAfterControllerRestart(t *testing.T) {
	f := newStorageControllerFixture(t)
	model, err := f.st.UpsertModel(&store.Model{Name: "adopted", Source: "local", SourceID: "adopted"})
	if err != nil {
		t.Fatal(err)
	}
	row, err := f.st.UpsertModelFile(&store.ModelFile{ModelID: model.ID, StorageID: f.cached.ID, Path: "adopted", State: proto.MFPresent, Acquisition: proto.ModelAcquireImported})
	if err != nil {
		t.Fatal(err)
	}
	intent, err := f.st.BeginDirectoryDeletion(*row, store.DirectoryDeletionTarget{NodeID: f.node.ID, Storage: *f.cached, Root: f.cached.Path})
	if err != nil {
		t.Fatal(err)
	}
	hub := &directoryRecoveryHub{storageHub: f.hub, fail: true, token: intent.TransferID, node: f.node.UUID}
	restarted := New(f.st, hub, f.c.log)
	if err := restarted.cacheWork(t.Context(), "recover-directories"); err != nil {
		t.Fatal(err)
	}
	key := fmt.Sprintf("directory/%d", row.ID)
	if _, queued := restarted.cacheQ.pending[key]; !queued {
		t.Fatal("restart did not enqueue durable directory deletion")
	}
	if err := restarted.cacheWork(t.Context(), key); err == nil {
		t.Fatal("lost reply was treated as success")
	}
	after, err := f.st.ModelFileByID(row.ID)
	if err != nil || after.Ready() || after.TransferID != intent.TransferID {
		t.Fatalf("lost intent: %+v %v", after, err)
	}
	if _, queued := restarted.cacheQ.pending[key]; !queued {
		t.Fatal("unknown result not scheduled for retry")
	}
	hub.fail = false
	if err := restarted.cacheWork(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.ModelFileByID(row.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("acknowledged intent remains: %v", err)
	}
	if hub.calls != 2 {
		t.Fatalf("remote calls=%d", hub.calls)
	}
	if err := restarted.cacheWork(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if hub.calls != 2 {
		t.Fatal("completed deletion issued another RPC")
	}
}
