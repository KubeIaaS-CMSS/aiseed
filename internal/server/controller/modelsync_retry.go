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
		sources, checkErr := c.peerSources(file.ModelID, target.ID, src.node.ID)
		if checkErr != nil {
			return result, checkErr
		}
		if len(sources) == 0 || !c.hub.Online(target.UUID) {
			return result, errors.New("selected peer is no longer available")
		}
		freshTarget, checkErr := c.store.NodeByID(target.ID)
		if checkErr != nil {
			return result, checkErr
		}
		src.node, src.path, src.sizeBytes = sources[0].node, sources[0].path, sources[0].sizeBytes
		target = freshTarget
		path, checkErr = c.storagePath(src.node, target)
		if checkErr != nil {
			return result, checkErr
		}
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
