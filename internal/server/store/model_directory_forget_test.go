package store

import (
	"errors"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
)

func TestForgetInspectedModelFileRequiresTheSameDirectory(t *testing.T) {
	f := newStorageFixture(t)
	row, err := f.st.UpsertModelFile(&ModelFile{ModelID: f.model.ID, StorageID: f.nfs.ID, Path: "org/old", State: proto.MFPresent, Acquisition: proto.ModelAcquireImported})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.UpsertModelFile(&ModelFile{ModelID: f.model.ID, StorageID: f.nfs.ID, Path: "org/new", State: proto.MFPresent}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.ForgetInspectedModelFile(*row); !errors.Is(err, ErrStateChanged) {
		t.Fatalf("changed directory: %v", err)
	}
	current, err := f.st.ModelFileByID(row.ID)
	if err != nil || current.Path != "org/new" {
		t.Fatalf("replacement lost: %+v %v", current, err)
	}
	if err := f.st.ForgetInspectedModelFile(*current); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.ModelFileByID(row.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("registration retained: %v", err)
	}
}
