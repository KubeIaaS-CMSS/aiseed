package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
)

func TestGuardedModelRemovalRetainsChangedDirectories(t *testing.T) {
	for _, shared := range []bool{false, true} {
		for _, complete := range []bool{false, true} {
			name := "local"
			if shared {
				name = "shared"
			}
			if complete {
				name += "_complete"
			} else {
				name += "_changed"
			}
			t.Run(name, func(t *testing.T) {
				r := newStorageTestRuntime(t)
				root := t.TempDir()
				kind := proto.StorageLocal
				if shared {
					kind = proto.StorageSharedDir
				}
				r.applyStorages([]proto.StorageTask{{ID: 2, Name: "models", Type: kind, Path: root}})
				<-r.storage.trigger
				r.checkStorages(context.Background(), true)
				target := filepath.Join(root, "example")
				if complete {
					writeModel(t, target, "weights")
				} else {
					if err := os.MkdirAll(target, 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(target, "keep.txt"), []byte("unrelated"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				method := proto.RPCModelEvict
				params := map[string]any{"path": target, "require_complete_model": true}
				if shared {
					method = proto.RPCStorageRemove
					params = map[string]any{"storage_id": 2, "rel_path": "example", "require_complete_model": true}
				}
				result, err := r.OnRPC(context.Background(), method, mustRaw(t, params))
				if err != nil {
					t.Fatal(err)
				}
				body, _ := json.Marshal(result)
				var response struct {
					Retained bool `json:"files_retained"`
				}
				if err := json.Unmarshal(body, &response); err != nil {
					t.Fatal(err)
				}
				_, statErr := os.Stat(target)
				if complete {
					if !os.IsNotExist(statErr) || response.Retained {
						t.Fatalf("complete directory not removed: %s stat=%v", body, statErr)
					}
				} else if statErr != nil || !response.Retained {
					t.Fatalf("changed directory was removed: %s stat=%v", body, statErr)
				}
			})
		}
	}
}
