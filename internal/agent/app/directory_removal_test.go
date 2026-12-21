package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"aiseed.ai/aiseed/internal/agent/storagemount"
	"aiseed.ai/aiseed/internal/proto"
)

func TestDirectoryRemovalReceiptSurvivesRestart(t *testing.T) {
	for _, shared := range []bool{false, true} {
		for _, complete := range []bool{false, true} {
			t.Run(map[bool]string{false: "local", true: "shared"}[shared]+map[bool]string{false: "/retained", true: "/removed"}[complete], func(t *testing.T) {
				r := newStorageTestRuntime(t)
				root, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				target := filepath.Join(root, "model")
				apply := func(n *NodeRuntime) {
					n.applyStorages([]proto.StorageTask{{ID: 2, Name: "models", Type: proto.StorageSharedDir, Path: root}})
					n.checkStorages(context.Background(), true)
				}
				apply(r.NodeRuntime)
				params := map[string]any{"path": target, "deletion_id": "intent-1"}
				if shared {
					params = map[string]any{"storage_id": 2, "rel_path": "model", "path": target, "deletion_id": "intent-1"}
				} else {
					root = r.ModelsRoot()
					target = filepath.Join(root, "model")
					params["path"] = target
				}
				if complete {
					writeModel(t, target, "original")
				} else {
					cacheEvictionModel(t, target, "keep")
				}
				result, err := r.OnRPC(context.Background(), "storage.directory.remove", mustRaw(t, params))
				if err != nil {
					t.Fatal(err)
				}
				raw, _ := json.Marshal(result)
				var got struct {
					DeletionID string `json:"deletion_id"`
					Removed    bool   `json:"removed"`
					Retained   bool   `json:"files_retained"`
				}
				if err := json.Unmarshal(raw, &got); err != nil {
					t.Fatal(err)
				}
				if got.DeletionID != "intent-1" || got.Removed != complete || got.Retained == complete {
					t.Fatalf("invalid receipt: %s", raw)
				}
				if complete {
					if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("original remains: %v", err)
					}
				} else {
					assertCacheEvictionContent(t, target, "keep")
					if err := os.RemoveAll(target); err != nil {
						t.Fatal(err)
					}
				}
				writeModel(t, target, "replacement")
				// Construct a fresh runtime using only the original state/model directories.
				restarted := newNodeRuntime(r.log, nil, r.ModelsRoot(), "none", metricsOnlyProber{}, nil)
				restarted.storage.manager = storagemount.New(storagemount.Options{Statfs: r.fs.statfs, MountinfoPath: r.fs.infoPath, ProbeDir: filepath.Join(t.TempDir(), "probe"), Logger: r.log})
				apply(restarted)
				canceled := false
				restarted.downloading["replacement"] = &modelDownload{target: target, cancel: func() { canceled = true }, done: make(chan struct{})}
				result, err = restarted.OnRPC(context.Background(), "storage.directory.remove", mustRaw(t, params))
				if err != nil {
					t.Fatal(err)
				}
				raw, _ = json.Marshal(result)
				var again struct {
					Removed  bool `json:"removed"`
					Retained bool `json:"files_retained"`
				}
				if err := json.Unmarshal(raw, &again); err != nil {
					t.Fatal(err)
				}
				if canceled {
					t.Fatal("receipt replay canceled the replacement writer")
				}
				if again.Removed != complete || again.Retained == complete {
					t.Fatalf("retry changed outcome: %s", raw)
				}
				content, err := os.ReadFile(filepath.Join(target, "model.safetensors"))
				if err != nil || string(content) != "replacement" {
					t.Fatalf("retry destroyed replacement: %q %v", content, err)
				}
			})
		}
	}
}

func TestDirectoryRemovalRejectsDifferentSharedPath(t *testing.T) {
	for _, expected := range []string{"", "/some/other/root/model"} {
		t.Run(expected, func(t *testing.T) {
			r := newStorageTestRuntime(t)
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(root, "model")
			writeModel(t, target, "uninspected")
			r.applyStorages([]proto.StorageTask{{ID: 2, Name: "models", Type: proto.StorageSharedDir, Path: root}})
			r.checkStorages(t.Context(), true)
			_, err = r.OnRPC(t.Context(), proto.RPCStorageDirectoryRemove, mustRaw(t, proto.DirectoryRemoveParams{StorageID: 2, RelPath: "model", Path: expected, DeletionID: "intent-1"}))
			if err == nil {
				t.Fatal("unbound or different shared path accepted")
			}
			data, readErr := os.ReadFile(filepath.Join(target, "model.safetensors"))
			if readErr != nil || string(data) != "uninspected" {
				t.Fatalf("wrong directory removed: %q %v", data, readErr)
			}
		})
	}
}

func TestDirectoryRemovalRefusesUnsafeOrCanceledRequests(t *testing.T) {
	for _, fault := range []string{"cancel", "missing identity", "outside root", "symlink", "receipt unavailable"} {
		t.Run(fault, func(t *testing.T) {
			r := newStorageTestRuntime(t)
			target := filepath.Join(r.ModelsRoot(), "model")
			writeModel(t, target, "preserve")
			p := proto.DirectoryRemoveParams{Path: target, DeletionID: "fault-test"}
			ctx := t.Context()
			switch fault {
			case "cancel":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			case "missing identity":
				p.DeletionID = ""
			case "outside root":
				p.Path = t.TempDir()
			case "symlink":
				alias := filepath.Join(r.ModelsRoot(), "alias")
				if err := os.Symlink(target, alias); err != nil {
					t.Fatal(err)
				}
				p.Path = alias
			case "receipt unavailable":
				if err := os.WriteFile(filepath.Join(r.stateDir, cacheEvictionDirectory), []byte("obstruction"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := r.OnRPC(ctx, proto.RPCStorageDirectoryRemove, mustRaw(t, p)); err == nil {
				t.Fatal("unsafe/canceled removal returned success")
			}
			content, err := os.ReadFile(filepath.Join(target, "model.safetensors"))
			if err != nil || string(content) != "preserve" {
				t.Fatalf("failed deletion destroyed original: %q %v", content, err)
			}
		})
	}
}
