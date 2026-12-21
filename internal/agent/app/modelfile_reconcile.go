package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"aiseed.ai/aiseed/internal/agent/modelscan"
	"aiseed.ai/aiseed/internal/agent/storagemount"
	"aiseed.ai/aiseed/internal/proto"
)

// reconcileModelFileTask is reconcileModelFile for a task that is not already
// replacing the parked one: retry marks a task run from a queue snapshot, which
// acts only while it is still the task parked for its key.
func (n *NodeRuntime) reconcileModelFileTask(ctx context.Context, mf proto.ModelFileTask, retry bool) {
	fail := func(err error) {
		if n.settleParkedModelFile(mf, retry) {
			n.failModelFile(mf, err)
		}
	}
	if mf.DesiredState != "present" {
		// Withdrawn: a task parked for its storage must not run when the
		// storage recovers, and the transfer that was writing for it stops.
		n.dlMu.Lock()
		if mf.DesiredState == "paused" && mf.TransferID != "" {
			n.fenceDownloadLocked(mf.Key, mf.TransferID)
		}
		if active := n.downloading[mf.Key]; active != nil && (mf.TransferID == "" || mf.TransferID == active.transferID) {
			active.cancel()
		}
		n.dlMu.Unlock()
		n.progress.discard(modelFileProgressKey(mf.Key))
		return
	}
	// Resolve the (possibly relative) target path to an absolute one under the
	// task's storage root — docker bind mounts require absolute paths. A task
	// for a storage that is not usable here yet waits for the next storage
	// check instead of writing into a bare mount point.
	root, ready, err := n.storageRoot(mf)
	if err != nil {
		fail(err)
		return
	}
	if !ready {
		n.waitForStorage(mf, retry)
		return
	}
	absTarget, err := resolveStorageTarget(root, taskTarget(mf))
	if err != nil {
		fail(err)
		return
	}
	// A write into a shared storage is assembled in a staging directory and
	// renamed into place, so other nodes never see a half-written model.
	workDir := absTarget
	if strings.TrimSpace(mf.Staging) != "" {
		if workDir, err = stagingWorkDir(root, mf.Staging); err != nil {
			fail(err)
			return
		}
	}

	if n.copyTaskRunning(mf, retry) {
		return
	}
	// Completion checks and registered/peer validation also read the storage.
	// Enter before any marker can turn stale bytes on bare backing into present.
	leave, parked := n.storageWork().enterOrPark(ctx, mf, absTarget, retry, n.reportModelFile)
	if parked {
		return
	}
	defer leave()
	// Public downloads are trusted only with a completion marker whose entire
	// file manifest still matches disk. Peer transfers are installed atomically,
	// and registered paths are an explicit user assertion, so those may use the
	// local structural validation while still reporting their real byte size.
	// The marker lives on the storage, which may be a hung NFS mount: it is read
	// outside dlMu, which every download and eviction on the node takes.
	marker, size, complete, err := completionOnDiskForTask(n, mf, absTarget)
	if err != nil {
		n.log.Debug("model file check postponed: the storage did not answer", "key", mf.Key, "path", absTarget, "err", err)
		n.parkStorageModelFile(mf, retry) // the next storage check retries it; an immediate retry would only spin
		return
	}
	if complete {
		if !n.settleParkedModelFile(mf, retry) {
			return
		}
		n.reportModelFile(proto.ModelFileStatus{
			Key: mf.Key, State: proto.MFPresent, Path: absTarget,
			BytesTotal: size, BytesDone: size,
			Revision:    manifestRevision(marker.Files),
			Acquisition: mf.Acquisition, TransferID: mf.TransferID,
		})
		return
	}
	copyWriter := mf.Acquisition == proto.ModelAcquireCopy
	var releaseSource func()
	copySource := mf.SourcePath
	if copyWriter && filepath.IsAbs(strings.TrimSpace(copySource)) {
		copySource, releaseSource, err = n.storageWork().holdPath(ctx, strings.TrimSpace(copySource), 0)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, storagemount.ErrUnresponsive) {
				n.parkStorageModelFile(mf, retry)
				return
			}
			var rpcError *proto.RPCError
			if !errors.As(err, &rpcError) || rpcError.Code != proto.ErrorStorageRemounting {
				fail(err)
				return
			}
			s := n.storageWork()
			if s.park(mf, false, retry) {
				n.reportModelFile(proto.ModelFileStatus{Key: mf.Key, State: proto.MFPending, Path: absTarget,
					TransferID: mf.TransferID, Acquisition: mf.Acquisition, TransferErrorCode: proto.ErrorStorageRemounting})
				if !retry {
					s.poke(false)
				}
			}
			return
		}
		defer func() {
			if releaseSource != nil {
				releaseSource()
			}
		}()
	}
	n.dlMu.Lock()
	if retry && !n.modelFileParked(mf) { // evicted or replaced while the marker was read
		n.dlMu.Unlock()
		return
	}
	if n.downloading[mf.Key] != nil { // started while the marker was read
		n.dlMu.Unlock()
		n.settleParkedModelFile(mf, retry)
		return
	}
	if (copyWriter || mf.Acquisition == proto.ModelAcquireDownload) && !n.writerSlotAvailableLocked(mf.Key, absTarget, copyWriter) {
		parkWriterModelFileForTask(n, mf, retry)
		n.dlMu.Unlock()
		return
	}
	if copyWriter || mf.Acquisition == proto.ModelAcquireDownload {
		// Claiming the queue entry and registering the writer happen under the
		// same dlMu hold that checked the slot, so an owner returning cannot
		// miss this task and eviction cannot slip between the check and the start.
		if !n.settleParkedModelFile(mf, retry) {
			n.dlMu.Unlock()
			return
		}
		if copyWriter {
			workerRelease := releaseSource
			releaseSource = nil // ownership passes to the registered worker
			workerTask := mf
			workerTask.SourcePath = copySource
			n.startTransferLocked(ctx, mf.Key, absTarget, true, mf.TransferID, func(ctx context.Context) {
				if workerRelease != nil {
					defer workerRelease()
				}
				n.copyModelDir(ctx, workerTask, workDir, absTarget)
			})
			return
		}
		n.startTransferLocked(ctx, mf.Key, absTarget, false, mf.TransferID, func(ctx context.Context) {
			n.downloadRepo(ctx, mf, workDir, absTarget)
		})
		return
	}
	n.dlMu.Unlock()
	if !n.settleParkedModelFile(mf, retry) {
		return
	}
	trustedAtomicPeer := mf.Acquisition == proto.ModelAcquirePeer && mf.TransferID != ""
	if mf.Acquisition == proto.ModelAcquireRegistered || trustedAtomicPeer {
		if size, err := validateModelDir(absTarget); err == nil {
			n.reportModelFile(proto.ModelFileStatus{
				Key: mf.Key, State: proto.MFPresent, Path: absTarget,
				BytesTotal: size, BytesDone: size,
				Acquisition: mf.Acquisition, TransferID: mf.TransferID,
			})
		} else if mf.Acquisition == proto.ModelAcquireRegistered && os.IsNotExist(err) {
			n.reportModelFile(proto.ModelFileStatus{
				Key: mf.Key, State: proto.MFAbsent, Path: absTarget,
				Acquisition: proto.ModelAcquireRegistered,
				Message:     "registered model path is absent: " + err.Error(),
			})
		} else if trustedAtomicPeer && os.IsNotExist(err) && modelscan.MissingDirectory(nil, absTarget) {
			// A receiver installs the directory before it leaves modelSyncs,
			// so seeing no receiver under one hold cannot be a transfer that
			// is about to report the copy present.
			n.syncMu.Lock()
			receiving := n.modelSyncs[mf.Key] != nil
			n.syncMu.Unlock()
			// The server takes this back only from a row it holds as ready
			// (store.UpdateModelFileStatus): a copy it recorded and this
			// node no longer has.
			if !receiving {
				n.reportModelFile(proto.ModelFileStatus{
					Key: mf.Key, State: proto.MFAbsent, Path: absTarget,
					Acquisition: proto.ModelAcquirePeer, TransferID: mf.TransferID,
				})
			}
		}
	}
}
