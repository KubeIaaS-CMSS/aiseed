package store

import (
	"errors"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
)

func TestModelFileLifecycleSharedDeletionCoversFutureNodes(t *testing.T) {
	s := &Store{}
	shared := FileRef{ModelID: 7, StorageID: 11}
	release, ok := s.TryEvictModelFile(shared)
	if !ok {
		t.Fatal("shared deletion refused")
	}
	for _, node := range []uint{0, 1, 1001} {
		ref := shared
		ref.NodeID = node
		if unpin, ok := s.tryPinModelFiles([]FileRef{ref}); ok {
			unpin()
			t.Errorf("shared deletion allowed reader on node %d", node)
		}
	}
	for _, ref := range []FileRef{{ModelID: 8, StorageID: 11, NodeID: 1}, {ModelID: 7, StorageID: 12, NodeID: 1}} {
		unpin, ok := s.tryPinModelFiles([]FileRef{ref})
		if !ok {
			t.Fatalf("unrelated file blocked: %+v", ref)
		}
		unpin()
	}
	release()
	release()
	unpin, ok := s.tryPinModelFiles([]FileRef{shared})
	if !ok {
		t.Fatal("reader blocked after deletion released")
	}
	if evict, ok := s.TryEvictModelFile(shared); ok {
		evict()
		t.Fatal("shared deletion crossed active read reservation")
	}
	unpin()
	if len(s.cacheLifecycle.files) != 0 {
		t.Fatalf("reservations leaked: %+v", s.cacheLifecycle.files)
	}
}

func TestModelFileLifecycleLocalDeletionAndAtomicPins(t *testing.T) {
	s := &Store{}
	local := FileRef{ModelID: 7, StorageID: 11, NodeID: 1}
	release, ok := s.TryEvictModelFile(local)
	if !ok {
		t.Fatal("local deletion refused")
	}
	other := local
	other.NodeID = 2
	unpin, ok := s.tryPinModelFiles([]FileRef{other, other})
	if !ok {
		t.Fatal("local deletion blocked another node")
	}
	if partial, ok := s.tryPinModelFiles([]FileRef{{ModelID: 9, StorageID: 11}, local}); ok {
		partial()
		t.Fatal("partial read reservation accepted")
	}
	probe, ok := s.TryEvictModelFile(FileRef{ModelID: 9, StorageID: 11})
	if !ok {
		t.Fatal("failed gang leaked its unrelated reservation")
	}
	probe()
	shared := local
	shared.NodeID = 0
	if evict, ok := s.TryEvictModelFile(shared); ok {
		evict()
		t.Fatal("shared deletion crossed local reservations")
	}
	release()
	release()
	if evict, ok := s.TryEvictModelFile(shared); ok {
		evict()
		t.Fatal("duplicate release removed another reader")
	}
	unpin()
	unpin()
	if len(s.cacheLifecycle.files) != 0 {
		t.Fatalf("reservations leaked: %+v", s.cacheLifecycle.files)
	}
}

func TestDirectoryDeletionRefusesRegistrationAndAcquisition(t *testing.T) {
	f := newStorageFixture(t)
	shared := FileRef{ModelID: f.model.ID, StorageID: f.nfs.ID}
	row, err := f.st.UpsertModelFile(&ModelFile{ModelID: shared.ModelID, StorageID: shared.StorageID, Path: "org/original", State: proto.MFPresent})
	if err != nil {
		t.Fatal(err)
	}
	release, ok := f.st.TryEvictModelFile(shared)
	if !ok {
		t.Fatal("reserve shared deletion")
	}
	defer release()
	for _, write := range []struct {
		name string
		call func() error
	}{
		{"upsert", func() error {
			_, err := f.st.UpsertModelFile(&ModelFile{ModelID: shared.ModelID, StorageID: shared.StorageID, Path: "org/replacement"})
			return err
		}},
		{"register", func() error { _, err := f.st.RegisterModelFile(shared, "org/replacement", 10); return err }},
		{"download", func() error { _, err := f.st.PrepareModelDownload(shared, "org/replacement"); return err }},
	} {
		t.Run(write.name, func(t *testing.T) {
			if err := write.call(); !errors.Is(err, ErrStateChanged) {
				t.Fatalf("path replaced during deletion: %v", err)
			}
		})
	}
	current, err := f.st.ModelFileByID(row.ID)
	if err != nil || !sameModelFileIdentity(*row, *current) {
		t.Fatalf("original registration changed: %+v %v", current, err)
	}
	release()
	if _, err := f.st.RegisterModelFile(shared, "org/replacement", 10); err != nil {
		t.Fatalf("registration did not recover after reservation: %v", err)
	}
}
