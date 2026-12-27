package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/store"
)

type directoryCacheRecoveryHub struct {
	*storageHub
	call func(string, string, any) (json.RawMessage, error)
}

func (h *directoryCacheRecoveryHub) CallNode(_ context.Context, node, method string, params any) (json.RawMessage, error) {
	return h.call(node, method, params)
}

// go test ./internal/server/controller -run '^TestSharedDirectoryDeletionResumesOnlyUnacknowledgedCachesAfterDatabaseReopen$' -count=1
func TestSharedDirectoryDeletionResumesOnlyUnacknowledgedCachesAfterDatabaseReopen(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "directory.db")
	st, err := store.Open(dbPath, bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	nodes := make([]*store.Node, 2)
	for i := range nodes {
		nodes[i], err = st.RegisterNode(fmt.Sprintf("cache-%d", i), store.HashToken(fmt.Sprintf("token-%d", i)), "cache")
		if err != nil {
			t.Fatal(err)
		}
	}
	storage, err := st.CreateStorage(&store.Storage{Name: "shared", Type: proto.StorageNFSCache, Enabled: true, AllNodes: true, Path: filepath.Join(root, "shared"), Export: "host:/models", CachePath: filepath.Join(root, "cache")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	model, err := st.UpsertModel(&store.Model{Source: "huggingface", SourceID: "org/model", Name: "downloaded"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := st.UpsertModelFile(&store.ModelFile{ModelID: model.ID, StorageID: storage.ID, Path: "org/model", State: proto.MFPresent, Acquisition: proto.ModelAcquireDownload})
	if err != nil {
		t.Fatal(err)
	}
	for i, node := range nodes {
		path := filepath.Join(root, "cache-0", "model")
		if i == 1 {
			path = "org/model" // not yet replaced with the agent's absolute path
		}
		if _, err := st.UpsertModelFile(&store.ModelFile{ModelID: model.ID, StorageID: storage.ID, NodeID: node.ID, Path: path, State: proto.MFPresent, Acquisition: proto.ModelAcquireCopy}); err != nil {
			t.Fatal(err)
		}
	}
	intent, err := st.BeginDirectoryDeletion(*source, store.DirectoryDeletionTarget{NodeID: nodes[0].ID, Storage: *storage, Root: storage.Path})
	if err != nil {
		t.Fatal(err)
	}
	caches, err := st.DirectoryDeletionCaches(*intent)
	if err != nil || len(caches) != 2 {
		t.Fatalf("withdrawn caches=%+v err=%v", caches, err)
	}
	for _, pending := range append(caches, *intent) {
		if task, ok := st.ModelFileTask(&pending, model); ok {
			t.Fatalf("receipt-aware removal also emitted a model task: %+v", task)
		}
	}
	sourcePath := filepath.Join(storage.Path, source.Path)
	cachePaths := []string{caches[0].Path, filepath.Join(storage.CachePath, "org/model")}
	writeDirectory := func(path, contents string) {
		t.Helper()
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "weights"), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	assertDirectory := func(path, want string) {
		t.Helper()
		got, err := os.ReadFile(filepath.Join(path, "weights"))
		if err != nil || string(got) != want {
			t.Fatalf("directory %s contents=%q err=%v, want %q", path, got, err, want)
		}
	}
	for _, path := range []string{sourcePath, cachePaths[0], cachePaths[1]} {
		writeDirectory(path, "original")
	}
	assertPending := func(expected store.ModelFile) {
		t.Helper()
		row, err := st.ModelFileByID(expected.ID)
		if err != nil || row.State != proto.MFDeleting || row.TransferID != expected.TransferID || row.Path != expected.Path || row.WriterNodeID != expected.WriterNodeID {
			t.Fatalf("durable intent changed: got=%+v want=%+v err=%v", row, expected, err)
		}
	}
	assertAbsent := func(id uint) {
		t.Helper()
		if _, err := st.ModelFileByID(id); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("completed row %d remains: %v", id, err)
		}
	}
	// The remote fixture keeps operation receipts across the control-plane
	// restart. A repeated operation returns its receipt without touching a
	// directory that appeared later at the same path.
	receipts := make(map[string]json.RawMessage)
	cacheCalls := [2]int{}
	sourceCalls := 0
	hub := &directoryCacheRecoveryHub{storageHub: &storageHub{}}
	hub.call = func(node, method string, params any) (json.RawMessage, error) {
		assertPending(*intent)
		if method == proto.RPCCacheEvict {
			p := params.(map[string]string)
			index := 0
			if node == nodes[1].UUID {
				index = 1
			} else if node != nodes[0].UUID {
				t.Fatalf("unexpected cache executor %s", node)
			}
			cache := caches[index]
			cachePath := cachePaths[index]
			if p["path"] != cachePath || p["eviction_id"] != cache.TransferID {
				t.Fatalf("cache identity changed: %+v want=%+v", p, cache)
			}
			assertPending(cache)
			if index == 1 {
				assertAbsent(caches[0].ID)
			}
			cacheCalls[index]++
			raw, replay := receipts[cache.TransferID]
			if !replay {
				if err := os.RemoveAll(cachePath); err != nil {
					t.Fatal(err)
				}
				raw, _ = json.Marshal(map[string]any{"removed": true, "path": cachePath, "eviction_id": cache.TransferID})
				receipts[cache.TransferID] = raw
				writeDirectory(cachePath, "replacement")
			}
			if index == 1 && cacheCalls[index] == 1 {
				return nil, context.DeadlineExceeded
			}
			if index == 1 && cacheCalls[index] == 2 {
				return json.Marshal(map[string]any{"removed": true, "path": cachePath, "eviction_id": "different-operation"})
			}
			return raw, nil
		}
		if method != proto.RPCStorageDirectoryRemove || node != nodes[0].UUID {
			t.Fatalf("unexpected source RPC %s %s", node, method)
		}
		for _, cache := range caches {
			assertAbsent(cache.ID)
		}
		p := params.(proto.DirectoryRemoveParams)
		want := proto.DirectoryRemoveParams{StorageID: storage.ID, RelPath: source.Path, Path: sourcePath, DeletionID: intent.TransferID}
		if p != want {
			t.Fatalf("source operation changed: got=%+v want=%+v", p, want)
		}
		sourceCalls++
		raw, replay := receipts[p.DeletionID]
		if !replay {
			if err := os.RemoveAll(p.Path); err != nil {
				t.Fatal(err)
			}
			raw, _ = json.Marshal(proto.DirectoryRemoveResult{StorageID: p.StorageID, RelPath: p.RelPath, Path: p.Path, DeletionID: p.DeletionID, Removed: true})
			receipts[p.DeletionID] = raw
			writeDirectory(p.Path, "replacement")
			return json.Marshal(proto.DirectoryRemoveResult{StorageID: p.StorageID, RelPath: p.RelPath, Path: p.Path, DeletionID: "different-operation", Removed: true})
		}
		return raw, nil
	}
	key := fmt.Sprintf("directory/%d", source.ID)
	c := New(st, hub, nil)
	if err := c.cacheWork(t.Context(), key); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unknown second cache result=%v", err)
	}
	assertAbsent(caches[0].ID)
	assertPending(caches[1])
	assertPending(*intent)
	assertDirectory(sourcePath, "original")
	if sourceCalls != 0 || cacheCalls != [2]int{1, 1} {
		t.Fatalf("source dispatched before cache confirmation: caches=%v source=%d", cacheCalls, sourceCalls)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = store.Open(dbPath, bus.New())
	if err != nil {
		t.Fatal(err)
	}
	c = New(st, hub, nil)
	if err := c.cacheWork(t.Context(), "recover-directories"); err != nil {
		t.Fatal(err)
	}
	if _, queued := c.cacheQ.pending[key]; !queued {
		t.Fatal("reopened database deletion was not recovered")
	}
	// A success for another operation cannot acknowledge the surviving cache.
	if err := c.cacheWork(t.Context(), key); err == nil {
		t.Fatal("wrong cache receipt consumed the pending deletion")
	}
	assertPending(caches[1])
	assertDirectory(sourcePath, "original")
	if sourceCalls != 0 {
		t.Fatal("wrong cache receipt allowed source deletion")
	}
	// The exact cache receipt permits the source RPC, whose wrong receipt
	// must in turn leave the original source intent durable.
	if err := c.cacheWork(t.Context(), key); err == nil {
		t.Fatal("wrong source receipt consumed the pending deletion")
	}
	assertAbsent(caches[1].ID)
	assertPending(*intent)
	if err := c.cacheWork(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	assertAbsent(source.ID)
	if cacheCalls != [2]int{1, 3} || sourceCalls != 2 {
		t.Fatalf("completed cache replayed or unfinished work lost: caches=%v source=%d", cacheCalls, sourceCalls)
	}
	replacement, err := st.UpsertModelFile(&store.ModelFile{ModelID: model.ID, StorageID: storage.ID, Path: source.Path, State: proto.MFPresent, Acquisition: proto.ModelAcquireImported})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteDirectoryDeletion(*intent); err != nil {
		t.Fatal(err)
	}
	if err := c.cacheWork(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if current, err := st.ModelFileByID(replacement.ID); err != nil || !current.Ready() {
		t.Fatalf("late completion consumed same-path replacement: %+v %v", current, err)
	}
	for _, path := range []string{sourcePath, cachePaths[0], cachePaths[1]} {
		assertDirectory(path, "replacement")
	}
	if cacheCalls != [2]int{1, 3} || sourceCalls != 2 {
		t.Fatal("completed operation dispatched another RPC")
	}
}
