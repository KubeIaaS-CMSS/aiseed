package app

import (
	"context"
	"path/filepath"

	"aiseed.ai/aiseed/internal/agent/storagemount"
	"aiseed.ai/aiseed/internal/proto"
)

// The storage check runs every 30 seconds. A shared storage's mount that
// dropped since the last one leaves the mount point a bare directory on the
// local disk, and a model written there would be reported present while the
// share never has it (ADR 0034 decision 1). So a write into a shared storage
// confirms the mount right before it starts, once past the mount point's
// remount gate (storages_remount.go): a remount closes the gate before it
// unmounts, so a mount point a remount has taken down is never mistaken for a
// dropped mount, and no remount comes between the confirmation and the write.

// backedFor is backed for the storage of a write task: true for the models
// root, a local storage and a node cache, which are local directories.
func (s *storageRuntime) backedFor(task proto.ModelFileTask) bool {
	if s == nil || task.StorageID == 0 || task.Cache {
		return true
	}
	s.mu.RLock()
	storageTask, ok := s.tasks[task.StorageID]
	s.mu.RUnlock()
	if !ok || !proto.StorageShared(storageTask.Type) {
		return true
	}
	return s.backed(storageSpec(storageTask))
}

// backed confirms that a shared storage the last check found ready is still
// backed by its share (storagemount.Manager.Backed). When it is not, it asks
// for a check at once, which reports the storage failed/not_mounted or, for a
// mount of this agent's own, mounts it again; the state it records stays the
// check's.
func (s *storageRuntime) backed(spec storagemount.Spec) bool {
	reason, _, err := s.manager.Backed(context.Background(), spec)
	if err == nil && reason == "" {
		return true
	}
	s.poke(false)
	return false
}

// requireBacking checks the most specific configured shared storage containing
// path. This includes ordinary bind mounts and existing shared directories,
// whose paths are independent of the model path. The caller holds the entry
// gate or has already registered a mount user, so remount cannot race the check.
func (s *storageRuntime) requireBacking(ctx context.Context, path string) error {
	err := s.checkBacking(ctx, path)
	if err != nil && s != nil {
		s.poke(false)
	}
	return err
}

// checkBacking leaves retry scheduling to its caller. A task already being
// retried by the storage check must not schedule that same check in a loop.
func (s *storageRuntime) checkBacking(ctx context.Context, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil {
		return nil
	}
	clean := filepath.Clean(path)
	var spec storagemount.Spec
	s.mu.RLock()
	for _, task := range s.tasks {
		candidate := storageSpec(task)
		if proto.StorageShared(candidate.Type) && candidate.Path != "" && pathWithin(filepath.Clean(candidate.Path), clean) && len(candidate.Path) > len(spec.Path) {
			spec = candidate
		}
	}
	s.mu.RUnlock()
	if spec.Path == "" {
		return nil
	}
	reason, detail, err := s.manager.Backed(ctx, spec)
	if err == nil && reason == "" {
		return nil
	}
	if err != nil {
		return err
	}
	return &proto.RPCError{Code: proto.ErrorStorageRemounting, Message: detail}
}
