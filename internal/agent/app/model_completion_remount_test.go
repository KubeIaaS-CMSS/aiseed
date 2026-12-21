package app

import (
	"path/filepath"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/pkg/modelrepo"
)

func completedStorageTask(t *testing.T, f *remountFlow) proto.ModelFileTask {
	t.Helper()
	task := modelWriterTask("complete", "model", proto.ModelAcquireDownload, "", "")
	task.StorageID = f.share.ID
	dir := filepath.Join(f.share.Path, "model")
	writeModel(t, dir, "weights")
	if _, err := writeCompletionMarker(dir, task, []modelrepo.File{{Path: "config.json"}, {Path: "model.safetensors"}}); err != nil {
		t.Fatal(err)
	}
	return task
}

func TestCompletedModelTaskWaitsAtRemountGate(t *testing.T) {
	f := newRemountFlow(t)
	task := completedStorageTask(t, f)
	release, done := f.remountHeldAt(t, 3, "")
	f.reconcileModelFile(t.Context(), task)
	_, parked := f.parkedModelFile(task.Key)
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !parked {
		t.Fatal("completion marker was trusted while the mount was absent")
	}
	f.checkStorages(t.Context(), true)
	if st := f.waitFile(t, task.Key, proto.MFPresent); st.State != proto.MFPresent {
		t.Fatalf("completed task did not recover: %+v", st)
	}
}

func TestCompletedModelTaskRefusesBareBacking(t *testing.T) {
	f := newRemountFlow(t)
	task := completedStorageTask(t, f)
	failNewMount(t, f)
	f.reconcileModelFile(t.Context(), task)
	if _, parked := f.parkedModelFile(task.Key); !parked {
		t.Fatal("completion marker on bare backing was reported present")
	}
	if count := f.fileStatusCount(task.Key); count != 0 {
		t.Fatalf("bare completed model reported %d statuses", count)
	}
	f.checkStorages(t.Context(), true)
	if st := f.waitFile(t, task.Key, proto.MFPresent); st.State != proto.MFPresent {
		t.Fatalf("completed task did not recover: %+v", st)
	}
}
