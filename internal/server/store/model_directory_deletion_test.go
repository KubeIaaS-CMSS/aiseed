package store

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/bus"
)

func TestDirectoryDeletionSurvivesDatabaseReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "directory.db")
	st, err := Open(path, bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	node, err := st.RegisterNode("writer", HashToken("writer"), "writer")
	if err != nil {
		t.Fatal(err)
	}

	tenantID := testTenantID(t, st)
	if err := st.SetTenantQuota(tenantID, QuotaModelStorageBytes, 20, 1); err != nil {
		t.Fatal(err)
	}
	checkUsage := func(reserved, running int64) {
		t.Helper()
		_, usage, err := st.TenantQuota(tenantID, QuotaModelStorageBytes)
		if err != nil || usage.Reserved != reserved || usage.Running != running {
			t.Fatalf("storage usage = %+v, err = %v; want reserved=%d running=%d", usage, err, reserved, running)
		}
	}
	model, err := st.UpsertModel(&Model{TenantID: tenantID, Source: "local", SourceID: "adopted", Name: "adopted"})
	if err != nil {
		t.Fatal(err)
	}
	row, err := st.RegisterModelFile(FileRef{ModelID: model.ID, StorageID: st.DefaultLocalStorageID(), NodeID: node.ID}, "/models/adopted", 20)
	if err != nil {
		t.Fatal(err)
	}
	checkUsage(0, 20)
	intent, err := st.BeginDirectoryDeletion(*row, DirectoryDeletionTarget{NodeID: node.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(path, bus.New())
	if err != nil {
		t.Fatal(err)
	}
	checkUsage(20, 0)
	pending, err := st.PendingDirectoryDeletions()
	if err != nil || len(pending) != 1 || !sameModelFileIdentity(pending[0], *intent) {
		t.Fatalf("durable identity lost: %+v %v", pending, err)
	}
	if _, err := st.RegisterModelFile(FileRef{ModelID: model.ID, StorageID: row.StorageID, NodeID: node.ID}, "/models/replacement", 20); !errors.Is(err, ErrCacheDeletionPending) {
		t.Fatalf("reopen permits replacement: %v", err)
	}
	stale := *intent
	stale.TransferID = "wrong-operation"
	if err := st.CompleteDirectoryDeletion(stale); !errors.Is(err, ErrStateChanged) {
		t.Fatalf("wrong intent acknowledged: %v", err)
	}
	checkUsage(20, 0)
	if err := st.CompleteDirectoryDeletion(*intent); err != nil {
		t.Fatal(err)
	}
	checkUsage(0, 0)
	if _, err := st.RegisterModelFile(FileRef{ModelID: model.ID, StorageID: row.StorageID, NodeID: node.ID}, "/models/replacement", 20); err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteDirectoryDeletion(*intent); err != nil {
		t.Fatal(err)
	}
	checkUsage(0, 20)
	if replacement, err := st.ModelFileAt(FileRef{ModelID: model.ID, StorageID: row.StorageID, NodeID: node.ID}); err != nil || replacement.Path != "/models/replacement" {
		t.Fatalf("old acknowledgement consumed replacement: %+v %v", replacement, err)
	}
}

func TestDirectoryDeletionFencesAliasRegistrationsUntilReceipt(t *testing.T) {
	f := newStorageFixture(t)
	alias, err := f.st.CreateStorage(&Storage{Name: "deletion-alias", Type: proto.StorageNFS, Enabled: true, AllNodes: true,
		Path: "/mnt/deletion-alias", Export: strings.TrimRight(f.nfs.Export, "/") + "/org"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ref := FileRef{ModelID: f.model.ID, StorageID: f.nfs.ID}
	row, err := f.st.RegisterModelFile(ref, "org/model", 20)
	if err != nil {
		t.Fatal(err)
	}
	intent, err := f.st.BeginDirectoryDeletion(*row, deletionTestTarget(t, f.st, f.nfs.ID, f.n1.ID))
	if err != nil {
		t.Fatal(err)
	}

	other, err := f.st.UpsertModel(&Model{Source: "local", SourceID: "alias-challenger", Name: "alias challenger"})
	if err != nil {
		t.Fatal(err)
	}
	aliasRef := FileRef{ModelID: other.ID, StorageID: alias.ID}
	if _, _, err := f.st.RegisterLocalModel(other, aliasRef, "model/weights", 20); !errors.Is(err, ErrCacheDeletionPending) {
		t.Fatalf("registration crossed an unfinished physical deletion: %v", err)
	}
	if _, err := f.st.PrepareSharedModelDownload(aliasRef, "model/weights", f.n1.ID, 0, nil); !errors.Is(err, ErrCacheDeletionPending) {
		t.Fatalf("download crossed an unfinished physical deletion: %v", err)
	}
	if _, err := f.st.RegisterModelFile(FileRef{ModelID: other.ID, StorageID: f.nfs.ID}, "org/model/weights", 20); !errors.Is(err, ErrCacheDeletionPending) {
		t.Fatalf("same-storage registration crossed an unfinished deletion: %v", err)
	}
	if _, err := f.st.RegisterModelFile(aliasRef, "independent/weights", 20); err != nil {
		t.Fatalf("an independent directory was blocked: %v", err)
	}
	if err := f.st.CompleteDirectoryDeletion(*intent); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.st.RegisterLocalModel(other, aliasRef, "model/weights", 20); err != nil {
		t.Fatalf("completed deletion still blocks the path: %v", err)
	}
}

func TestDirectoryDeletionSharedFenceIncludesNewCaches(t *testing.T) {
	f := newStorageFixture(t)
	row, err := f.st.UpsertModelFile(&ModelFile{ModelID: f.model.ID, StorageID: f.cache.ID, Path: "org/model", State: proto.MFPresent, Acquisition: proto.ModelAcquireImported})
	if err != nil {
		t.Fatal(err)
	}
	cache, err := f.st.UpsertModelFile(&ModelFile{ModelID: f.model.ID, StorageID: f.cache.ID, NodeID: f.n1.ID, Path: "/cache/model", State: proto.MFPresent, Acquisition: proto.ModelAcquireCopy})
	if err != nil {
		t.Fatal(err)
	}
	intent, err := f.st.BeginDirectoryDeletion(*row, deletionTestTarget(t, f.st, row.StorageID, f.n1.ID))
	if err != nil {
		t.Fatal(err)
	}
	caches, err := f.st.DirectoryDeletionCaches(*intent)
	if err != nil || len(caches) != 1 || caches[0].ID != cache.ID || caches[0].TransferID == "" {
		t.Fatalf("caches not withdrawn atomically: %+v %v", caches, err)
	}
	if err := f.st.CompleteDirectoryDeletion(*intent); !errors.Is(err, ErrCacheDeletionPending) {
		t.Fatalf("shared deletion outran caches: %v", err)
	}
	ref := FileRef{ModelID: f.model.ID, StorageID: f.cache.ID, NodeID: f.n2.ID}
	for _, attempt := range []struct {
		name  string
		write func() error
	}{
		{"register", func() error { _, err := f.st.RegisterModelFile(ref, "/cache/new", 10); return err }},
		{"acquire", func() error { _, err := f.st.EnsureModelAcquisition(ref, "new", 0); return err }},
		{"copy", func() error { _, err := f.st.PrepareModelCopy(ref, "new"); return err }},
		{"upsert", func() error {
			_, err := f.st.UpsertModelFile(&ModelFile{ModelID: ref.ModelID, StorageID: ref.StorageID, NodeID: ref.NodeID, Path: "/cache/new", State: proto.MFPresent})
			return err
		}},
	} {
		t.Run(attempt.name, func(t *testing.T) {
			if err := attempt.write(); !errors.Is(err, ErrCacheDeletionPending) {
				t.Fatalf("future cache accepted: %v", err)
			}
		})
	}
	if err := f.st.DeleteNode(f.n1.UUID); !errors.Is(err, ErrCacheDeletionPending) {
		t.Fatalf("persisted writer removed: %v", err)
	}
	if err := f.st.SetStorageNodePath(f.cache.ID, f.n1.ID, "/different"); !errors.Is(err, ErrCacheDeletionPending) {
		t.Fatalf("writer mount changed: %v", err)
	}
	if err := f.st.CompleteCacheDeletion(&caches[0]); err != nil {
		t.Fatal(err)
	}
	if err := f.st.CompleteDirectoryDeletion(*intent); err != nil {
		t.Fatal(err)
	}
}

func TestDirectoryDeletionIntentRollsBackAllRows(t *testing.T) {
	f := newStorageFixture(t)
	row, err := f.st.UpsertModelFile(&ModelFile{ModelID: f.model.ID, StorageID: f.cache.ID, Path: "org/model", State: proto.MFPresent, Acquisition: proto.ModelAcquireImported})
	if err != nil {
		t.Fatal(err)
	}
	cache, err := f.st.UpsertModelFile(&ModelFile{ModelID: f.model.ID, StorageID: f.cache.ID, NodeID: f.n1.ID, Path: "/cache/model", State: proto.MFPresent})
	if err != nil {
		t.Fatal(err)
	}
	injected := errors.New("intent write failed")
	calls := 0
	name := "directory_deletion_failure"
	if err := f.st.db.Callback().Update().Before("gorm:update").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table == "model_files" {
			calls++
			if calls == 2 {
				tx.AddError(injected)
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	defer f.st.db.Callback().Update().Remove(name)
	if _, err := f.st.BeginDirectoryDeletion(*row, deletionTestTarget(t, f.st, row.StorageID, f.n1.ID)); !errors.Is(err, injected) {
		t.Fatalf("failure not propagated: %v", err)
	}
	for _, expected := range []*ModelFile{row, cache} {
		current, err := f.st.ModelFileByID(expected.ID)
		if err != nil || !sameModelFileIdentity(*current, *expected) {
			t.Fatalf("partially withdrawn: %+v %v", current, err)
		}
	}
}

func TestDirectoryReadAdmissionUsesIndexedIdentityLookups(t *testing.T) {
	f := newStorageFixture(t)
	var plan []struct{ Detail string }
	if err := f.st.db.Raw(`EXPLAIN QUERY PLAN SELECT * FROM model_files WHERE id IN (?) AND NOT EXISTS (SELECT 1 FROM model_files withdrawn WHERE withdrawn.model_id = model_files.model_id AND withdrawn.storage_id = model_files.storage_id AND withdrawn.node_id = 0 AND withdrawn.state = ?)`, []uint{1, 2}, proto.MFDeleting).Scan(&plan).Error; err != nil {
		t.Fatal(err)
	}
	searched := false
	for _, step := range plan {
		if strings.Contains(step.Detail, "SCAN model_files") || strings.Contains(step.Detail, "SCAN withdrawn") {
			t.Fatalf("fleet scan in admission: %+v", plan)
		}
		searched = searched || strings.Contains(step.Detail, "SEARCH withdrawn USING INDEX")
	}
	if !searched {
		t.Fatalf("missing composite identity index: %+v", plan)
	}
}

func TestDirectoryDeletionRejectsIdentityMutators(t *testing.T) {
	for _, name := range []string{"register local", "writer", "peer source", "peer rate", "copy source"} {
		t.Run(name, func(t *testing.T) {
			f := newStorageFixture(t)
			row, err := f.st.RegisterModelFile(FileRef{ModelID: f.model.ID, StorageID: f.local.ID, NodeID: f.n1.ID}, "/models/original", 20)
			if err != nil {
				t.Fatal(err)
			}
			intent, err := f.st.BeginDirectoryDeletion(*row, deletionTestTarget(t, f.st, row.StorageID, f.n1.ID))
			if err != nil {
				t.Fatal(err)
			}
			switch name {
			case "register local":
				_, _, err = f.st.RegisterLocalModel(f.model, FileRef{StorageID: f.local.ID, NodeID: f.n1.ID}, "/models/replacement", 30)
			case "writer":
				err = f.st.SetModelFileWriter(row.ID, f.n2.ID)
			case "peer source":
				err = f.st.SetModelSyncSource(FileRef{ModelID: f.model.ID, StorageID: f.local.ID, NodeID: f.n1.ID}, f.n2.ID)
			case "peer rate":
				err = f.st.SetModelSyncRate(FileRef{ModelID: f.model.ID, StorageID: f.local.ID, NodeID: f.n1.ID}, 10)
			case "copy source":
				err = f.st.SetModelCopySource(row.ID, f.cache.ID, f.n2.ID)
			}
			if !errors.Is(err, ErrCacheDeletionPending) {
				t.Errorf("identity mutator accepted unresolved removal: %v", err)
			}
			current, err := f.st.ModelFileByID(row.ID)
			if err != nil || !sameModelFileIdentity(*intent, *current) || current.WriterNodeID != intent.WriterNodeID {
				t.Fatalf("intent changed: %+v %v", current, err)
			}
		})
	}
}

func TestDirectoryDeletionIgnoresLateScanResult(t *testing.T) {
	f := newStorageFixture(t)
	row, err := f.st.UpsertModelFile(&ModelFile{ModelID: f.model.ID, StorageID: f.nfs.ID, Path: "org/model", State: proto.MFPresent, Acquisition: proto.ModelAcquireImported})
	if err != nil {
		t.Fatal(err)
	}
	// A real scan callback can span a delete transaction. It uses the old page
	// snapshot after the intent has already been committed.
	seen := ScanSighting{Covers: func(string) bool { return true }, Found: map[string]int64{row.Path: 999}}
	f.st.db.Callback().Query().After("gorm:after_query").Register("begin_directory_after_scan", func(tx *gorm.DB) {
		if tx.Statement.Table != "model_files" {
			return
		}
		if rows, ok := tx.Statement.Dest.(*[]ModelFile); ok && len(*rows) == 1 && (*rows)[0].ID == row.ID && (*rows)[0].State == proto.MFPresent {
			f.st.db.Callback().Query().Remove("begin_directory_after_scan")
			if _, err := f.st.BeginDirectoryDeletion(*row, deletionTestTarget(t, f.st, row.StorageID, f.n1.ID)); err != nil {
				t.Fatal(err)
			}
		}
	})
	defer f.st.db.Callback().Query().Remove("begin_directory_after_scan")
	if _, err := f.st.ApplyStorageScan(f.nfs.ID, seen); err != nil {
		t.Fatal(err)
	}
	current, err := f.st.ModelFileByID(row.ID)
	if err != nil || current.State != proto.MFDeleting || current.TransferID == "" {
		t.Fatalf("scan resurrected pending removal: %+v %v", current, err)
	}
}

func deletionTestTarget(t *testing.T, st *Store, storageID, nodeID uint) DirectoryDeletionTarget {
	t.Helper()
	storage, err := st.StorageByID(storageID)
	if err != nil {
		t.Fatal(err)
	}
	node, err := st.NodeByID(nodeID)
	if err != nil {
		t.Fatal(err)
	}
	eff, ok, err := st.EffectiveStorageForNode(storage, node)
	if err != nil || !ok {
		t.Fatalf("effective target: %v %v", ok, err)
	}
	return DirectoryDeletionTarget{NodeID: nodeID, Storage: *storage, Root: eff.Path}
}
