package controller

import (
	"context"
	"errors"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/internal/server/netplan"
	"aiseed.ai/aiseed/internal/server/network"
	"aiseed.ai/aiseed/internal/server/store"
)

var errModelSyncOwnerChanged = errors.New("model sync attempt is no longer owned")

// Capacity is temporary. Keep the selected source and explicit rate while each
// retry obtains fresh receiver credentials; it must not poison the peer pair.
// A side whose storage is being remounted is temporary too, but bounded: the
// agent's gate already waited as long as a remount may take, so the copy
// retries it once, and a second refusal in a row ends it with that side's
// code (ADR 0099 decision 2).
func (c *Controller) copyModelWithRelayRetry(ctx context.Context, key string, run *modelSyncRun, src peerSource, target *store.Node, file *store.ModelFile, path netplan.StoragePath) (proto.ModelSyncCopyResult, error) {
	rate := copyRateLimit(file.RateLimit, src.rateLimitKiB)
	// remounts counts the attempts in a row a side refused for a remount.
	remounts := 0
	for {
		if err := ctx.Err(); err != nil {
			return proto.ModelSyncCopyResult{}, err
		}
		current, err := c.modelFileByIDForCopy(file.ID, run.tenantID)
		if err != nil {
			return proto.ModelSyncCopyResult{}, err
		}
		if current.ModelID != file.ModelID || c.syncs.current(key) != run {
			return proto.ModelSyncCopyResult{}, errModelSyncOwnerChanged
		}
		freshTarget, err := c.nodeByIDForTransfer(target.ID, run.tenantID)
		if err != nil {
			return proto.ModelSyncCopyResult{}, err
		}
		if _, err := c.storageForCopy(current.StorageID, run.tenantID); err != nil {
			return proto.ModelSyncCopyResult{}, err
		}
		sources, err := c.peerSourcesForTenant(file.ModelID, target.ID, src.node.ID, run.tenantID)
		if err != nil {
			return proto.ModelSyncCopyResult{}, err
		}
		if len(sources) == 0 || !c.hub.Online(freshTarget.UUID) {
			return proto.ModelSyncCopyResult{}, errors.New("selected peer is no longer available")
		}
		src.node, src.path, src.sizeBytes = sources[0].node, sources[0].path, sources[0].sizeBytes
		target = freshTarget
		path, err = c.storagePath(src.node, target)
		if err != nil {
			return proto.ModelSyncCopyResult{}, err
		}
		result, err := c.hub.CopyModelPath(ctx, proto.ModelSyncCopyRequest{
			TransferID: run.transferID, Key: key, SourceNodeUUID: src.node.UUID, SourcePath: src.path,
			TargetNodeUUID: target.UUID, TargetPath: file.Path, TargetStorageID: file.StorageID,
			SourceIP: path.SourceIP, TargetIP: path.TargetIP, ExpectedFileBytes: src.sizeBytes,
			RateLimitKBs: rate, AllowRelay: network.PeerRelayAllowed(src.node, target),
		})
		var remount *messages.PeerRemountRefusal
		var changed bool
		var markErr error
		switch {
		case errors.Is(err, messages.ErrPeerRelayBusy):
			remounts = 0
			changed, markErr = c.store.MarkModelSyncWaiting(refOf(file), run.transferID, messages.PeerRelayBusy().Error(), messages.ErrorPeerRelayBusy)
		case errors.As(err, &remount):
			remounts++
			if remounts > 1 {
				return result, remount.Outcome()
			}
			changed, markErr = c.store.MarkModelSyncWaiting(refOf(file), run.transferID, remount.Error(), proto.ErrorStorageRemounting)
		default:
			return result, err
		}
		if markErr != nil {
			return result, markErr
		}
		if !changed {
			return result, errModelSyncOwnerChanged
		}
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return result, ctx.Err()
		case <-timer.C:
		}
		var checkErr error
		nextID := auth.NewUUID()
		c.syncs.mu.Lock()
		if c.syncs.byKey[key] != run || run.canceled.Load() || ctx.Err() != nil {
			c.syncs.mu.Unlock()
			return result, errModelSyncOwnerChanged
		}
		changed, checkErr = c.store.RestartModelSyncIfActive(refOf(file), run.transferID, nextID, src.node.ID, src.sizeBytes, rate)
		if changed {
			run.transferID = nextID
		}
		c.syncs.mu.Unlock()
		if checkErr != nil {
			return result, checkErr
		}
		if !changed {
			return result, errModelSyncOwnerChanged
		}
	}
}
