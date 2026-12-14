package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/agent/engine"
	"aiseed.ai/aiseed/internal/agent/runtime/recording"
	"aiseed.ai/aiseed/internal/proto"
)

type heldFileIO struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	read    bool
}

func newHeldFileIO() *heldFileIO {
	return &heldFileIO{entered: make(chan struct{}), release: make(chan struct{})}
}
func (h *heldFileIO) hold() { h.once.Do(func() { close(h.entered); <-h.release }) }
func (h *heldFileIO) Read(p []byte) (int, error) {
	h.hold()
	if h.read {
		return 0, io.EOF
	}
	h.read = true
	return copy(p, "hello"), nil
}
func (h *heldFileIO) Write(p []byte) (int, error) { h.hold(); return len(p), nil }

func storageStreamHeader(kind string) proto.StreamHeader {
	return proto.StreamHeader{Kind: kind, StorageID: 7, Rel: "files/stream.txt", Staging: proto.StorageUploadStagingRel("cp", "stream"), Size: 5, Overwrite: true}
}
func callFileStream(f *remountFlow, kind string, stream *heldFileIO) error {
	if kind == proto.StreamStorageUpload {
		return f.ReceiveStorageUpload(context.Background(), storageStreamHeader(kind), stream)
	}
	return f.SendStorageDownload(context.Background(), storageStreamHeader(kind), stream)
}
func prepareStreamFile(t *testing.T, f *remountFlow) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(f.share.Path, "files"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.share.Path, "files/stream.txt"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestStorageFileStreamsWaitForRemountBeforeTouchingFiles(t *testing.T) {
	for _, kind := range []string{proto.StreamStorageUpload, proto.StreamStorageDownload} {
		t.Run(kind, func(t *testing.T) {
			f := newRemountFlow(t)
			prepareStreamFile(t, f)
			release, remounted := f.remountHeldAt(t, 3, "")
			stream := newHeldFileIO()
			done := make(chan error, 1)
			go func() { done <- callFileStream(f, kind, stream) }()
			select {
			case <-stream.entered:
				close(stream.release)
				release()
				<-remounted
				<-done
				t.Fatal("stream reached file I/O while the original mount was absent")
			case <-time.After(50 * time.Millisecond):
			}
			release()
			if err := <-remounted; err != nil {
				t.Fatal(err)
			}
			select {
			case <-stream.entered:
			case <-time.After(time.Second):
				t.Fatal("stream did not resume on new mount")
			}
			close(stream.release)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestStorageFileStreamsPreventRemountUntilTheStreamEnds(t *testing.T) {
	for _, kind := range []string{proto.StreamStorageUpload, proto.StreamStorageDownload} {
		t.Run(kind, func(t *testing.T) {
			f := newRemountFlow(t)
			prepareStreamFile(t, f)
			stream := newHeldFileIO()
			done := make(chan error, 1)
			go func() { done <- callFileStream(f, kind, stream) }()
			select {
			case <-stream.entered:
			case <-time.After(time.Second):
				t.Fatal("stream did not begin")
			}
			_, err := f.storage.rpcRemount(context.Background(), mustRaw(t, proto.StorageRemountParams{StorageID: 7}))
			close(stream.release)
			if streamErr := <-done; streamErr != nil {
				t.Fatal(streamErr)
			}
			if remountingCode(t, err) != proto.ErrorStorageRemountInUse {
				t.Fatalf("active stream allowed remount: %v", err)
			}
			if got := f.host.options(f.share.Path); got != "rw,noatime" {
				t.Fatalf("active stream mount changed to %q", got)
			}
			if _, err := f.storage.rpcRemount(context.Background(), mustRaw(t, proto.StorageRemountParams{StorageID: 7})); err != nil {
				t.Fatalf("finished stream retained occupancy: %v", err)
			}
		})
	}
}

func failNewMount(t *testing.T, f *remountFlow) {
	t.Helper()
	release, done := f.remountHeldAt(t, 3, "mount.nfs: Connection timed out")
	release()
	if err := <-done; remountingCode(t, err) != proto.ErrorStorageRemountMountFailed {
		t.Fatalf("remount: %v", err)
	}
}
func TestStorageFileStreamsRefuseBareDirectoryAfterFailedRemountAndRecover(t *testing.T) {
	f := newRemountFlow(t)
	prepareStreamFile(t, f)
	failNewMount(t, f)
	// The cached status is intentionally still ready. No background check has run.
	upload := &rwBuffer{in: strings.NewReader("hello")}
	if err := f.ReceiveStorageUpload(context.Background(), storageStreamHeader(proto.StreamStorageUpload), upload); err == nil {
		t.Fatal("upload wrote through stale ready facts to the bare host directory")
	}
	if _, err := os.Stat(filepath.Join(f.share.Path, ".aiseed/incoming")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("bare host staging exists: %v", err)
	}
	var download bytes.Buffer
	if err := f.SendStorageDownload(context.Background(), storageStreamHeader(proto.StreamStorageDownload), &download); storageFilesCode(err) != proto.StorageFilesErrNotWritable {
		t.Fatalf("download exposed bare directory: %v, %q", err, download.String())
	}
	var head proto.StorageDownloadHead
	if err := json.Unmarshal(bytes.TrimSpace(download.Bytes()), &head); err != nil || head.Code != proto.StorageFilesErrNotWritable {
		t.Fatalf("download refusal wire = %q, %v", download.String(), err)
	}
	var status proto.StorageFilesStatus
	if err := json.Unmarshal(bytes.TrimSpace(upload.out.Bytes()), &status); err != nil || status.State != proto.StorageFilesFailed || status.Code != proto.StorageFilesErrNotWritable {
		t.Fatalf("upload refusal wire = %q, %v", upload.out.String(), err)
	}
	download.Reset()
	f.storage.reads.mu.Lock()
	users := len(f.storage.reads.paths)
	f.storage.reads.mu.Unlock()
	f.storage.gates.mu.Lock()
	gates := len(f.storage.gates.points)
	f.storage.gates.mu.Unlock()
	if users != 0 || gates != 0 {
		t.Fatalf("refused streams retained users=%d, gates=%d", users, gates)
	}
	f.checkStorages(context.Background(), true)
	upload = &rwBuffer{in: strings.NewReader("hello")}
	hdr := storageStreamHeader(proto.StreamStorageUpload)
	hdr.Rel = "files/recovered.txt"
	if err := f.ReceiveStorageUpload(context.Background(), hdr, upload); err != nil {
		t.Fatalf("recovered upload: %v", err)
	}
	if err := f.SendStorageDownload(context.Background(), storageStreamHeader(proto.StreamStorageDownload), &download); err != nil {
		t.Fatalf("recovered download: %v", err)
	}
}

func TestOrdinarySharedBindDoesNotCreateAContainerOnTheBareDirectory(t *testing.T) {
	f := newRemountFlow(t)
	failNewMount(t, f)
	model := t.TempDir()
	writeModel(t, model, "weights")
	record := filepath.Join(t.TempDir(), "container.json")
	driver := recording.New(record)
	statuses := make(chan proto.InstanceStatus, 32)
	e := engine.NewWithProber(driver, func(st proto.InstanceStatus) { statuses <- st }, slog.New(slog.DiscardHandler), t.TempDir(), metricsOnlyProber{}, engine.WithStorageGate(func(ctx context.Context, paths []string) (func(), error) {
		return f.storage.enterAll(ctx, paths, time.Second)
	}))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	spec := proto.InstanceDesiredState{UUID: "plain-bind", DesiredState: "running", Image: "test:v1", ModelPath: model, ResolvedLaunch: proto.ResolvedLaunch{Mounts: []proto.MountSpec{{Source: filepath.Join(f.share.Path, "ordinary"), Target: "/ordinary"}}}}
	e.SetDesiredFull(ctx, []proto.InstanceDesiredState{spec})
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for {
		select {
		case st := <-statuses:
			if st.State != proto.InstFailed {
				continue
			}
			if st.RuntimeFailure == nil || st.RuntimeFailure.Code != proto.ErrorStorageRemounting {
				t.Fatalf("failure has no storage admission code: %+v", st)
			}
			if _, err := os.Stat(record); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed shared bind created a container: %v", err)
			}
			goto recovered
		case <-timer.C:
			t.Fatal("ordinary shared bind was not refused before container creation")
		}
	}
recovered:
	f.checkStorages(context.Background(), true)
	e.ApplyUpdate(ctx, []proto.InstanceDesiredState{spec}, nil)
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case <-statuses:
			if _, err := os.Stat(record); err == nil {
				e.SetDesiredFull(ctx, nil)
				return
			}
		case <-deadline.C:
			t.Fatal("recovered shared bind never created a container")
		}
	}
}
