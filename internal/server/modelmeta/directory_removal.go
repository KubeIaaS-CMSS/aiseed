package modelmeta

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"aiseed.ai/aiseed/internal/proto"
)

// DirectoryRemoval contains an already committed deletion intent, resolved to
// its fixed receipt owner. Complete consumes that exact snapshot atomically;
// this protocol use case has no database dependency.
type DirectoryRemoval struct {
	NodeUUID string
	Params   proto.DirectoryRemoveParams
	Caches   []DirectoryCacheRemoval
	Complete func() error
}

// DirectoryCacheRemoval is one cache withdrawn with a shared directory. Each
// cache is acknowledged before the authoritative copy is removed.
type DirectoryCacheRemoval struct {
	NodeUUID   string
	Path       string
	EvictionID string
	Complete   func() error
}

// Run executes while the caller holds the directory's resource reservation.
// Errors retain the intent: cancellation is never proof of no remote mutation.
func (op DirectoryRemoval) Run(ctx context.Context, call func(context.Context, string, string, any) (json.RawMessage, error)) (bool, error) {
	if call == nil {
		return false, errors.New("node RPC is not configured")
	}
	if op.Params.DeletionID == "" || op.NodeUUID == "" || op.Complete == nil {
		return false, fmt.Errorf("directory removal has no committed intent")
	}
	for _, cache := range op.Caches {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if cache.EvictionID == "" || cache.NodeUUID == "" || cache.Complete == nil {
			return false, fmt.Errorf("cache removal has no committed intent")
		}
		callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		raw, err := call(callCtx, cache.NodeUUID, proto.RPCCacheEvict, map[string]string{"path": cache.Path, "eviction_id": cache.EvictionID})
		cancel()
		if err != nil {
			return false, err
		}
		var ack struct {
			Removed    bool   `json:"removed"`
			Path       string `json:"path"`
			EvictionID string `json:"eviction_id"`
		}
		if err := json.Unmarshal(raw, &ack); err != nil || !ack.Removed || ack.Path != filepath.Clean(cache.Path) || ack.EvictionID != cache.EvictionID {
			return false, fmt.Errorf("node did not confirm exact cache deletion")
		}
		if err := cache.Complete(); err != nil {
			return false, err
		}
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	callCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	raw, err := call(callCtx, op.NodeUUID, proto.RPCStorageDirectoryRemove, op.Params)
	if err != nil {
		return false, err
	}
	var ack proto.DirectoryRemoveResult
	if err := json.Unmarshal(raw, &ack); err != nil || ack.DeletionID != op.Params.DeletionID || ack.StorageID != op.Params.StorageID || ack.RelPath != op.Params.RelPath || ack.Removed == ack.FilesRetained {
		return false, fmt.Errorf("node did not confirm exact directory deletion")
	}
	if ack.Path != filepath.Clean(op.Params.Path) {
		return false, fmt.Errorf("node confirmed a different directory")
	}
	if err := op.Complete(); err != nil {
		return false, err
	}
	return ack.FilesRetained, nil
}
