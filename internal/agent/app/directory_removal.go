package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"aiseed.ai/aiseed/internal/agent/modelscan"
	"aiseed.ai/aiseed/internal/proto"
)

// directoryRemoval is the storage owner's receipt-aware removal adapter.
// Models owns writer cancellation; the adapter asks through its narrow method
// and never borrows that owner's mutex or holds the storage mutex across I/O.
type directoryRemoval struct {
	stateDir string
	roots    func() []string
	remove   func(context.Context, string, func() (bool, error), func() error) error
}

func (s *storageRuntime) rpcDirectoryRemove(ctx context.Context, raw json.RawMessage) (any, error) {
	var p proto.DirectoryRemoveParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if s == nil {
		return nil, errStoragesUnavailable
	}
	if strings.TrimSpace(p.DeletionID) == "" || len(p.DeletionID) > 256 {
		return nil, fmt.Errorf("directory removal requires deletion_id (at most 256 bytes)")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var root, target string
	if p.StorageID != 0 {
		var err error
		root, status, err := s.readyMount(p.StorageID)
		if err != nil {
			return nil, err
		}
		if !status.Writable {
			return nil, errStorageReadOnly
		}
		target, err = proto.JoinWithin(root, p.RelPath)
		if err != nil {
			return nil, err
		}
		if !filepath.IsAbs(p.Path) || target != filepath.Clean(p.Path) {
			return nil, fmt.Errorf("shared directory removal path changed since inspection")
		}
		if strings.HasPrefix(filepath.Clean(p.RelPath), proto.StorageMetaDir) {
			return nil, fmt.Errorf("cannot remove storage metadata")
		}
		return s.removeAdoptedDirectory(ctx, p, root, target)
	}
	if p.RelPath != "" || !filepath.IsAbs(p.Path) {
		return nil, fmt.Errorf("local directory removal requires absolute path")
	}
	target = filepath.Clean(p.Path)
	for _, candidate := range s.removal.roots() {
		candidate = filepath.Clean(candidate)
		if pathWithin(candidate, target) && target != candidate && len(candidate) > len(root) {
			root = candidate
		}
	}
	if root == "" {
		return nil, fmt.Errorf("directory removal path is outside models root")
	}
	return s.removeAdoptedDirectory(ctx, p, root, target)
}

func (s *storageRuntime) removeAdoptedDirectory(ctx context.Context, p proto.DirectoryRemoveParams, rootPath, target string) (any, error) {
	if s.removal.stateDir == "" || pathWithin(target, filepath.Clean(s.removal.stateDir)) {
		return nil, fmt.Errorf("directory removal requires separate durable agent state")
	}
	rel, err := filepath.Rel(rootPath, target)
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == cacheEvictionDirectory {
			return nil, fmt.Errorf("cannot remove directory receipt storage")
		}
	}
	result := proto.DirectoryRemoveResult{StorageID: p.StorageID, RelPath: p.RelPath, Path: target, DeletionID: p.DeletionID}
	action := func() error {
		leave, err := s.enter(ctx, target, 0)
		if err != nil {
			return err
		}
		defer leave()
		if p.StorageID != 0 {
			current, status, err := s.readyMount(p.StorageID)
			if err != nil {
				return err
			}
			if current != rootPath || !status.Writable {
				return fmt.Errorf("shared directory removal storage changed before execution")
			}
		}
		if err := s.requireBacking(ctx, target); err != nil {
			return err
		}
		root, err := os.OpenRoot(rootPath)
		if err != nil {
			return err
		}
		defer root.Close()
		state, err := os.OpenRoot(s.removal.stateDir)
		if err != nil {
			return err
		}
		defer state.Close()
		receipt := cacheEvictionReceipt(target, "directory/"+p.DeletionID)
		retained := receipt + ".retained"
		inspectReceipt := func() (bool, error) {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			kept, err := directoryRetained(state, retained)
			if err != nil {
				return false, err
			}
			if kept {
				result.FilesRetained = true
				return true, nil
			}
			removed, err := cacheEvictionDetached(root, state, rel, receipt)
			if err != nil {
				return false, err
			}
			if removed {
				err = removeCacheWithReceipt(ctx, root, state, rel, receipt, root.RemoveAll)
				result.Removed = err == nil
				return true, err
			}
			return false, cacheEvictionNoSymlinks(root, rel)
		}
		remove := func() error {
			// Missing paths are final removals; unreadable paths never become success.
			if _, err := root.Lstat(rel); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			} else if err == nil {
				complete, err := modelscan.CanRemoveDirectory(ctx, rootPath, target)
				if err != nil {
					return err
				}
				if !complete {
					if err := writeDirectoryRetained(ctx, state, retained); err != nil {
						return err
					}
					result.FilesRetained = true
					return nil
				}
			}
			if err := removeCacheWithReceipt(ctx, root, state, rel, receipt, root.RemoveAll); err != nil {
				return err
			}
			result.Removed = true
			return nil
		}
		return s.removal.remove(ctx, target, inspectReceipt, remove)
	}
	// Shared operations participate in the mount gate and backing check. Local
	// paths use the model owner's path serialization without requiring a mount.
	if p.StorageID != 0 {
		err = s.do(p.StorageID, "directory_remove/"+rel, s.limits().remove, action)
	} else {
		err = action()
	}
	if err != nil {
		return nil, err
	}
	return result, nil
}

func directoryRetained(state *os.Root, receipt string) (bool, error) {
	if err := cacheEvictionNoSymlinks(state, receipt); err != nil {
		return false, err
	}
	info, err := state.Lstat(receipt)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() != 0 {
		return false, fmt.Errorf("invalid retained directory receipt")
	}
	return true, nil
}

func writeDirectoryRetained(ctx context.Context, state *os.Root, receipt string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := makeCacheEvictionDir(state, cacheEvictionDirectory); err != nil {
		return err
	}
	if err := syncCacheEvictionDir(state, "."); err != nil {
		return err
	}
	if err := cacheEvictionNoSymlinks(state, receipt); err != nil {
		return err
	}
	f, err := state.OpenFile(receipt, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	err = errors.Join(f.Sync(), f.Close())
	if err != nil {
		return err
	}
	return syncCacheEvictionDir(state, cacheEvictionDirectory)
}
