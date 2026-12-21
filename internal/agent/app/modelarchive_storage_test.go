package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/agent/storagemount"
	"aiseed.ai/aiseed/internal/proto"
)

type heldArchiveReader struct {
	*bytes.Reader
	hold *heldFileIO
}

func (r heldArchiveReader) Read(p []byte) (int, error) {
	r.hold.hold()
	return r.Reader.Read(p)
}

func archiveFixture(t *testing.T) []byte {
	t.Helper()
	root := filepath.Join(t.TempDir(), "model")
	writeModel(t, root, "model weights")
	var archive bytes.Buffer
	if err := (&NodeRuntime{}).StreamModelArchive(t.Context(), root, &archive); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}

func callModelArchive(ctx context.Context, f *remountFlow, receive bool, hold *heldFileIO, archive []byte) error {
	path := filepath.Join(f.share.Path, "model")
	if receive {
		return f.ReceiveModelArchive(ctx, path, heldArchiveReader{bytes.NewReader(archive), hold})
	}
	return f.StreamModelArchive(ctx, path, hold)
}

func TestModelArchiveStreamsPreventRemountUntilCompletion(t *testing.T) {
	archive := archiveFixture(t)
	for _, receive := range []bool{false, true} {
		t.Run(map[bool]string{false: "read", true: "write"}[receive], func(t *testing.T) {
			f := newRemountFlow(t)
			writeModel(t, filepath.Join(f.share.Path, "model"), "original")
			hold := newHeldFileIO()
			done := make(chan error, 1)
			go func() { done <- callModelArchive(t.Context(), f, receive, hold, archive) }()
			select {
			case <-hold.entered:
			case <-time.After(3 * time.Second):
				t.Fatal("archive did not start")
			}
			_, err := f.storage.rpcRemount(t.Context(), mustRaw(t, proto.StorageRemountParams{StorageID: f.share.ID}))
			close(hold.release)
			if streamErr := <-done; streamErr != nil {
				t.Fatal(streamErr)
			}
			if remountingCode(t, err) != proto.ErrorStorageRemountInUse {
				t.Fatalf("active archive allowed remount: %v", err)
			}
			if _, err := f.storage.rpcRemount(t.Context(), mustRaw(t, proto.StorageRemountParams{StorageID: f.share.ID})); err != nil {
				t.Fatalf("completed archive retained occupancy: %v", err)
			}
		})
	}
}

func TestModelArchiveStreamsWaitForRemountAndRespectCancellation(t *testing.T) {
	archive := archiveFixture(t)
	for _, receive := range []bool{false, true} {
		t.Run(map[bool]string{false: "read", true: "write"}[receive], func(t *testing.T) {
			f := newRemountFlow(t)
			writeModel(t, filepath.Join(f.share.Path, "model"), "original")
			release, remounted := f.remountHeldAt(t, 3, "")
			hold := newHeldFileIO()
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- callModelArchive(ctx, f, receive, hold, archive) }()
			select {
			case <-hold.entered:
				close(hold.release)
				cancel()
				release()
				<-remounted
				<-done
				t.Fatal("archive touched files while the mount was absent")
			case <-time.After(50 * time.Millisecond):
			}
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatalf("waiting archive cancellation: %v", err)
			}
			release()
			if err := <-remounted; err != nil {
				t.Fatal(err)
			}
			close(hold.release)
			if err := callModelArchive(t.Context(), f, receive, hold, archive); err != nil {
				t.Fatalf("archive after remount: %v", err)
			}
		})
	}
}

func TestModelArchiveStreamsRefuseBareBackingAndRecover(t *testing.T) {
	f := newRemountFlow(t)
	path := filepath.Join(f.share.Path, "model")
	writeModel(t, path, "bare weights must not escape")
	archive := archiveFixture(t)
	failNewMount(t, f)
	for _, receive := range []bool{false, true} {
		var out bytes.Buffer
		var err error
		if receive {
			err = f.ReceiveModelArchive(t.Context(), filepath.Join(f.share.Path, "new-model"), bytes.NewReader(archive))
		} else {
			err = f.StreamModelArchive(t.Context(), path, &out)
		}
		if remountingCode(t, err) != proto.ErrorStorageRemounting || out.Len() != 0 {
			t.Fatalf("receive=%v used bare backing: err=%v output=%d", receive, err, out.Len())
		}
	}
	if _, err := os.Stat(filepath.Join(f.share.Path, "new-model")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("archive created bare directory: %v", err)
	}
	f.checkStorages(t.Context(), true)
	if err := f.StreamModelArchive(t.Context(), path, io.Discard); err != nil {
		t.Fatalf("recovered archive read: %v", err)
	}
	if err := f.ReceiveModelArchive(t.Context(), filepath.Join(f.share.Path, "new-model"), bytes.NewReader(archive)); err != nil {
		t.Fatalf("recovered archive write: %v", err)
	}
}

func TestPeerModelSenderChecksBackingBeforeDial(t *testing.T) {
	f := newRemountFlow(t)
	path := filepath.Join(f.share.Path, "model")
	writeModel(t, path, "bare weights")
	failNewMount(t, f)
	_, err := f.rpcModelSyncSend(t.Context(), mustRaw(t, proto.ModelSyncSendParams{
		SourcePath: path, Token: "token", Fingerprint: "fingerprint", SourceIP: "127.0.0.1", Endpoints: []string{"127.0.0.1:1"},
	}))
	if remountingCode(t, err) != proto.ErrorStorageRemounting {
		t.Fatalf("peer sender reached transport before backing admission: %v", err)
	}
}

func TestModelArchiveAliasRefusesBareBacking(t *testing.T) {
	f := newRemountFlow(t)
	writeModel(t, filepath.Join(f.share.Path, "model"), "bare weights")
	link := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(f.share.Path, link); err != nil {
		t.Fatal(err)
	}
	archive := archiveFixture(t)
	failNewMount(t, f)
	var out bytes.Buffer
	if err := f.StreamModelArchive(t.Context(), filepath.Join(link, "model"), &out); remountingCode(t, err) != proto.ErrorStorageRemounting || out.Len() != 0 {
		t.Fatalf("archive alias exposed bare backing: %v, %d bytes", err, out.Len())
	}
	if err := f.ReceiveModelArchive(t.Context(), filepath.Join(link, "new-model"), bytes.NewReader(archive)); remountingCode(t, err) != proto.ErrorStorageRemounting {
		t.Fatalf("archive alias wrote bare backing: %v", err)
	}
}

func TestModelPathDoesNotDuplicateAStalledCanonicalLookup(t *testing.T) {
	f := newRemountFlow(t)
	path := filepath.Join(f.share.Path, "model")
	writeModel(t, path, "weights")
	entered, unblock := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- f.storage.manager.Do(0, "model_path/"+path, time.Second, func() error {
			close(entered)
			<-unblock
			return nil
		})
	}()
	<-entered
	_, release, err := f.storage.holdPath(t.Context(), path, 0)
	if release != nil {
		release()
	}
	close(unblock)
	if heldErr := <-done; heldErr != nil {
		t.Fatal(heldErr)
	}
	if !errors.Is(err, storagemount.ErrUnresponsive) {
		t.Fatalf("stalled path lookup was duplicated: %v", err)
	}
	if _, err := f.storage.rpcRemount(t.Context(), mustRaw(t, proto.StorageRemountParams{StorageID: f.share.ID})); err != nil {
		t.Fatalf("failed admission retained the mount: %v", err)
	}
}
