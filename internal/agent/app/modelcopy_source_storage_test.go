package app

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/proto"
)

func sourceStorageCopy(t *testing.T, f *remountFlow, otherMount bool, alias ...bool) proto.ModelFileTask {
	t.Helper()
	source := filepath.Join(f.share.Path, "source")
	writeModel(t, source, "weights")
	task := modelWriterTask("source-copy", "copies/model", proto.ModelAcquireCopy, source, "")
	if len(alias) > 0 && alias[0] {
		link := filepath.Join(t.TempDir(), "alias")
		if err := os.Symlink(f.share.Path, link); err != nil {
			t.Fatal(err)
		}
		task.SourcePath = filepath.Join(link, "source")
	}
	if otherMount {
		other := f.share
		path, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		other.ID, other.Path, other.Export, other.Existing = 8, path, "nas:/destination", true
		if _, err := f.host.run(context.Background(), "mount", "-t", "nfs", "-o", "rw,noatime", other.Export, other.Path); err != nil {
			t.Fatal(err)
		}
		f.applyStorages([]proto.StorageTask{f.share, other})
		f.checkStorages(context.Background(), true)
		task.StorageID = other.ID
	}
	return task
}

func TestSameNodeCopyThroughAliasProtectsSource(t *testing.T) {
	f := newRemountFlow(t)
	task := sourceStorageCopy(t, f, false, true)
	failNewMount(t, f)
	f.reconcileModelFile(t.Context(), task)
	_, parked := f.parkedModelFile(task.Key)
	f.dlMu.Lock()
	active := f.downloading[task.Key]
	f.dlMu.Unlock()
	if active != nil {
		<-active.done
	}
	if !parked || active != nil {
		t.Fatalf("alias copy read bare source: parked=%v active=%v", parked, active != nil)
	}
	f.checkStorages(t.Context(), true)
	if st := f.waitFile(t, task.Key, proto.MFPresent, proto.MFFailed); st.State != proto.MFPresent {
		t.Fatalf("alias copy did not recover: %+v", st)
	}
}

func TestSameNodeCopyDoesNotRetryWhileSourceIsStillUnmounted(t *testing.T) {
	f := newRemountFlow(t)
	task := sourceStorageCopy(t, f, false)
	failNewMount(t, f)
	f.reconcileModelFile(t.Context(), task)
	// A real subsequent check can still fail. Keep every new mount unavailable.
	f.host.onMount = func(int) string { return "mount.nfs: Connection timed out" }
	select {
	case <-f.storage.trigger:
	default:
	}
	f.checkStorages(t.Context(), true)
	select {
	case <-f.storage.trigger:
		t.Fatal("unavailable source immediately scheduled another mount check")
	default:
	}
	if _, parked := f.parkedModelFile(task.Key); !parked {
		t.Fatal("unavailable source lost its pending copy")
	}
	f.host.onMount = nil
	f.checkStorages(t.Context(), true)
	if st := f.waitFile(t, task.Key, proto.MFPresent, proto.MFFailed); st.State != proto.MFPresent {
		t.Fatalf("source recovery did not resume copy: %+v", st)
	}
}

func TestCanceledCopySourceAdmissionDoesNotConsumeThePendingTask(t *testing.T) {
	f := newRemountFlow(t)
	task := sourceStorageCopy(t, f, false)
	f.parkStorageModelFile(task, false)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	f.reconcileModelFileTask(ctx, task, true)
	if count := f.fileStatusCount(task.Key); count != 0 {
		t.Fatalf("canceled source admission reported %d statuses", count)
	}
	if _, parked := f.parkedModelFile(task.Key); !parked {
		t.Fatal("canceled source admission consumed its pending task")
	}
	f.dlMu.Lock()
	active := len(f.downloading)
	f.dlMu.Unlock()
	if active != 0 || f.storage.inUse(f.share.ID, f.share.Path) {
		t.Fatal("canceled source admission retained a worker or source hold")
	}
}

func TestSameNodeCopyProtectsSourceStorageUntilWorkerReturns(t *testing.T) {
	for _, otherMount := range []bool{false, true} {
		name := "local_target"
		if otherMount {
			name = "other_mount_target"
		}
		t.Run(name, func(t *testing.T) {
			f := newRemountFlow(t)
			task := sourceStorageCopy(t, f, otherMount)
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			f.Bind(func(kind string, value any) error {
				if kind != proto.TStatusModelFile {
					return nil
				}
				st := value.(proto.ModelFileStatus)
				f.mu.Lock()
				f.files = append(f.files, st)
				f.mu.Unlock()
				if st.Key == task.Key && st.Preparation != nil {
					once.Do(func() { close(entered); <-release })
				}
				return nil
			})
			f.reconcileModelFile(context.Background(), task)
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("copy did not start")
			}
			_, err := f.storage.rpcRemount(context.Background(), mustRaw(t, proto.StorageRemountParams{StorageID: f.share.ID}))
			close(release)
			st := f.waitFile(t, task.Key, proto.MFPresent, proto.MFFailed)
			if st.State != proto.MFPresent {
				t.Fatalf("copy failed: %+v", st)
			}
			if remountingCode(t, err) != proto.ErrorStorageRemountInUse {
				t.Fatalf("active source copy allowed remount: %v", err)
			}
			if _, err := f.storage.rpcRemount(context.Background(), mustRaw(t, proto.StorageRemountParams{StorageID: f.share.ID})); err != nil {
				t.Fatalf("finished source copy retained occupancy: %v", err)
			}
		})
	}
}

func TestSameNodeCopyParksDuringSourceRemountAndRecovers(t *testing.T) {
	for _, otherMount := range []bool{false, true} {
		name := "local_target"
		if otherMount {
			name = "other_mount_target"
		}
		t.Run(name, func(t *testing.T) {
			f := newRemountFlow(t)
			task := sourceStorageCopy(t, f, otherMount)
			f.host.mu.Lock()
			newMount := f.host.count + 2
			f.host.mu.Unlock()
			release, done := f.remountHeldAt(t, newMount, "")
			f.reconcileModelFile(context.Background(), task)
			_, parked := f.parkedModelFile(task.Key)
			f.dlMu.Lock()
			active := f.downloading[task.Key] != nil
			f.dlMu.Unlock()
			release()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if !parked || active {
				f.dlMu.Lock()
				worker := f.downloading[task.Key]
				f.dlMu.Unlock()
				if worker != nil {
					<-worker.done
				}
				t.Fatalf("copy used source during remount: parked=%v active=%v", parked, active)
			}
			st := f.lastFile(t, task.Key)
			if st.State != proto.MFPending || st.TransferErrorCode != proto.ErrorStorageRemounting || st.TransferID != task.TransferID {
				t.Fatalf("parked copy status: %+v", st)
			}
			f.checkStorages(context.Background(), true)
			if st := f.waitFile(t, task.Key, proto.MFPresent, proto.MFFailed); st.State != proto.MFPresent {
				t.Fatalf("copy did not recover: %+v", st)
			}
		})
	}
}

func TestSameNodeCopyRefusesBareSourceAfterFailedRemount(t *testing.T) {
	f := newRemountFlow(t)
	task := sourceStorageCopy(t, f, false)
	failNewMount(t, f)
	f.reconcileModelFile(context.Background(), task)
	_, parked := f.parkedModelFile(task.Key)
	f.dlMu.Lock()
	active := f.downloading[task.Key]
	f.dlMu.Unlock()
	if active != nil {
		<-active.done
	}
	if !parked || active != nil {
		t.Fatalf("copy read the bare source directory: parked=%v active=%v", parked, active != nil)
	}
	if _, err := os.Stat(filepath.Join(f.modelsDir, task.TargetPath)); !os.IsNotExist(err) {
		t.Fatalf("refused source copy created a destination: %v", err)
	}
	f.checkStorages(context.Background(), true)
	if st := f.waitFile(t, task.Key, proto.MFPresent, proto.MFFailed); st.State != proto.MFPresent {
		t.Fatalf("copy did not recover: %+v", st)
	}
}
