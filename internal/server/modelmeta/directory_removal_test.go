package modelmeta

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
)

func TestDirectoryRemovalRequiresExactAcknowledgment(t *testing.T) {
	for _, shared := range []bool{false, true} {
		for _, fault := range []string{"removed", "retained", "empty", "malformed", "token", "storage", "relative path", "absolute path", "both outcomes", "neither outcome"} {
			t.Run(map[bool]string{false: "local/", true: "shared/"}[shared]+fault, func(t *testing.T) {
				p := proto.DirectoryRemoveParams{Path: "/models/model", DeletionID: "intent"}
				if shared {
					p.StorageID, p.RelPath = 4, "model"
				}
				completed := 0
				op := DirectoryRemoval{NodeUUID: "owner", Params: p, Complete: func() error { completed++; return nil }}
				retained, err := op.Run(t.Context(), func(_ context.Context, node, method string, params any) (json.RawMessage, error) {
					if node != "owner" || method != proto.RPCStorageDirectoryRemove || params != p {
						t.Fatalf("changed request: %s %s %+v", node, method, params)
					}
					ack := proto.DirectoryRemoveResult{Path: p.Path, DeletionID: p.DeletionID, StorageID: p.StorageID, RelPath: p.RelPath, Removed: true}
					switch fault {
					case "empty":
						return nil, nil
					case "malformed":
						return json.RawMessage(`{`), nil
					case "retained":
						ack.Removed, ack.FilesRetained = false, true
					case "token":
						ack.DeletionID = "another"
					case "storage":
						ack.StorageID++
					case "relative path":
						ack.RelPath = "another"
					case "absolute path":
						ack.Path = "/replacement/model"
					case "both outcomes":
						ack.FilesRetained = true
					case "neither outcome":
						ack.Removed = false
					}
					return json.Marshal(ack)
				})
				valid := fault == "removed" || fault == "retained"
				if valid {
					if err != nil || completed != 1 || retained != (fault == "retained") {
						t.Fatalf("outcome=%v completed=%d err=%v", retained, completed, err)
					}
				} else if err == nil || completed != 0 {
					t.Fatalf("invalid acknowledgment consumed intent: completed=%d err=%v", completed, err)
				}
			})
		}
	}
}

func TestDirectoryRemovalStopsBeforeAuthoritativeCopyOnCacheFailure(t *testing.T) {
	for _, fault := range []string{"rpc", "ack", "commit", "directory commit", "success"} {
		t.Run(fault, func(t *testing.T) {
			injected := errors.New("injected persistence/RPC failure")
			cacheComplete, dirCalls, dirComplete := 0, 0, 0
			op := DirectoryRemoval{NodeUUID: "writer", Params: proto.DirectoryRemoveParams{StorageID: 4, RelPath: "model", Path: "/models/model", DeletionID: "directory"},
				Caches: []DirectoryCacheRemoval{{NodeUUID: "cache-owner", Path: "/cache/model", EvictionID: "cache", Complete: func() error {
					cacheComplete++
					if fault == "commit" {
						return injected
					}
					return nil
				}}},
				Complete: func() error {
					dirComplete++
					if fault == "directory commit" {
						return injected
					}
					return nil
				},
			}
			_, err := op.Run(t.Context(), func(_ context.Context, node, method string, params any) (json.RawMessage, error) {
				if method == proto.RPCCacheEvict {
					if node != "cache-owner" {
						t.Fatal("wrong cache executor")
					}
					if fault == "rpc" {
						return nil, injected
					}
					if fault == "ack" {
						return json.RawMessage(`{"removed":true,"path":"/cache/model","eviction_id":"another"}`), nil
					}
					return json.RawMessage(`{"removed":true,"path":"/cache/model","eviction_id":"cache"}`), nil
				}
				dirCalls++
				if method != proto.RPCStorageDirectoryRemove || node != "writer" || cacheComplete != 1 {
					t.Fatal("authoritative copy dispatched before cache completion")
				}
				return json.Marshal(proto.DirectoryRemoveResult{StorageID: 4, RelPath: "model", Path: "/models/model", DeletionID: "directory", Removed: true})
			})
			if fault == "success" {
				if err != nil || dirComplete != 1 {
					t.Fatalf("completion: %v %d", err, dirComplete)
				}
				return
			}
			if err == nil {
				t.Fatal("failure swallowed")
			}
			if fault != "ack" && !errors.Is(err, injected) {
				t.Fatalf("failure changed: %v", err)
			}
			if fault != "directory commit" && (dirCalls != 0 || dirComplete != 0) {
				t.Fatal("cache failure allowed directory removal")
			}
		})
	}
}

func TestDirectoryRemovalCanceledBeforeDispatch(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, caches := range []bool{false, true} {
		op := DirectoryRemoval{NodeUUID: "owner", Params: proto.DirectoryRemoveParams{Path: "/models/model", DeletionID: "intent"}, Complete: func() error { t.Fatal("canceled completion"); return nil }}
		if caches {
			op.Caches = []DirectoryCacheRemoval{{NodeUUID: "cache", Path: "/cache/model", EvictionID: "cache-intent", Complete: func() error { t.Fatal("canceled cache completion"); return nil }}}
		}
		_, err := op.Run(ctx, func(context.Context, string, string, any) (json.RawMessage, error) {
			t.Fatal("canceled intent dispatched")
			return nil, nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation=%v", err)
		}
	}
}
