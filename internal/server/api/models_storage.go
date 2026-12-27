package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/deployment"
	"aiseed.ai/aiseed/internal/server/planning"
	"aiseed.ai/aiseed/internal/server/store"
)

// Model operations that name a storage: download into it, copy between two
// locations, delete from it. Every write first asks the storage whether it
// accepts writes (store.StorageAcceptsWrites), which is what "disabled" means.

// targetStorage resolves the storage a request names; zero is the default
// storage, falling back to the default local storage.
func (a *apiHandlers) targetStorage(tenantID, id uint) (*store.Storage, error) {
	if id != 0 {
		return a.d.Store.StorageByIDForTenant(id, tenantID)
	}
	if rows, err := a.d.Store.ListStoragesForTenant(tenantID); err == nil && len(rows) > 0 {
		for i := range rows {
			if rows[i].IsDefault {
				return &rows[i], nil
			}
		}
		return &rows[0], nil
	}
	return a.d.Store.StorageByIDForTenant(a.d.Store.DefaultLocalStorageID(), tenantID)
}

// localStorageForNode is the local storage a per-node request without a
// storage means: the requested one, the node's existing copy's, or the
// default local storage.
func (a *apiHandlers) localStorageForNode(tenantID, modelID uint, node *store.Node, requested uint) (*store.Storage, error) {
	if requested != 0 {
		return a.d.Store.StorageByIDForTenant(requested, tenantID)
	}
	if current, err := a.d.Store.ModelFileByModelNode(modelID, node.ID); err == nil {
		return a.d.Store.StorageByIDForTenant(current.StorageID, tenantID)
	}
	return a.d.Store.StorageByIDForTenant(a.d.Store.DefaultLocalStorageID(), tenantID)
}

func writeStorageWriteErr(w http.ResponseWriter, storage *store.Storage, err error) {
	switch {
	case errors.Is(err, store.ErrStorageDisabled):
		writeProductError(w, http.StatusConflict, ErrorStorageDisabled, "storage "+storage.Name+" is read-only (disabled)", map[string]any{"storage": storage.Name})
	case errors.Is(err, store.ErrStorageNotWritable):
		writeProductError(w, http.StatusConflict, ErrorStorageNotWritable, "no node can write to storage "+storage.Name, map[string]any{"storage": storage.Name})
	default:
		writeStoreErr(w, err)
	}
}

// downloadModel starts a public download into a storage: onto each named node
// for a local storage, or once through a writer node for a shared storage.
func (a *apiHandlers) downloadModel(w http.ResponseWriter, r *http.Request) {
	id := parseUint(chi.URLParam(r, "id"))
	var req struct {
		NodeUUID  string   `json:"node_uuid"`
		NodeUUIDs []string `json:"node_uuids"`
		StorageID uint     `json:"storage_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	m, err := a.modelForRequest(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if strings.EqualFold(strings.TrimSpace(m.Source), "local") {
		writeProductError(w, http.StatusBadRequest, ErrorLocalModelPublicDownload, "local models cannot be downloaded from a public repository", nil)
		return
	}
	uuids := req.NodeUUIDs
	if strings.TrimSpace(req.NodeUUID) != "" {
		uuids = append([]string{strings.TrimSpace(req.NodeUUID)}, uuids...)
	}
	var storage *store.Storage
	if req.StorageID == 0 && len(uuids) == 1 {
		node, err := a.nodeForRequest(r, uuids[0], store.GrantActionUse)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		storage, err = a.localStorageForNode(requestTenantID(r.Context()), m.ID, node, 0)
		if err != nil {
			writeStoreErr(w, err)
			return
		}
	} else if storage, err = a.targetStorage(requestTenantID(r.Context()), req.StorageID); err != nil {
		writeStoreErr(w, err)
		return
	}
	if err := a.d.Store.StorageAcceptsWrites(storage); err != nil {
		writeStorageWriteErr(w, storage, err)
		return
	}
	if proto.StorageShared(storage.Type) {
		if len(uuids) > 1 {
			writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "choose exactly one writer for a shared storage", map[string]any{"field": "node_uuids", "detail": "choose exactly one writer for a shared storage"})
			return
		}
		writerUUID := ""
		if len(uuids) == 1 {
			writerUUID = strings.TrimSpace(uuids[0])
			if writerUUID == "" {
				writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "writer node cannot be empty", map[string]any{"field": "node_uuids", "detail": "writer node cannot be empty"})
				return
			}
			if _, err := a.nodeForRequest(r, writerUUID, store.GrantActionUse); err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
		} else {
			// The deployment service's automatic writer selection is platform
			// scoped. Pick an allowed writer here so a shared download cannot
			// start through a node outside the active tenant's grant.
			picked, pickErr := a.pickStorageNodeForTenant(r.Context(), storage, true, func(node *store.Node) bool {
				if _, grantErr := a.nodeForRequest(r, node.UUID, store.GrantActionUse); grantErr != nil {
					return false
				}
				return deployment.AdmitModelDownloadNode(m, node) == nil
			})
			if pickErr != nil {
				writeUseCaseErr(w, pickErr)
				return
			}
			writerUUID = picked.UUID
		}
		a.downloadIntoShared(w, m, storage, writerUUID)
		return
	}
	if len(uuids) == 0 {
		writeProductError(w, http.StatusBadRequest, ErrorModelPathRequired, "choose the nodes to download onto", nil)
		return
	}
	for _, uuid := range uuids {
		node, err := a.nodeForRequest(r, uuid, store.GrantActionUse)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if _, applies, err := a.d.Store.EffectiveStorageForNode(storage, node); err != nil || !applies {
			writeProductError(w, http.StatusConflict, ErrorStorageUnavailableOnNode, "storage "+storage.Name+" does not apply to node "+nodeDisplayName(node), map[string]any{"node": node.UUID, "storage": storage.Name})
			return
		}
		if err := deployment.AdmitModelDownloadNode(m, node); err != nil {
			writeErr(w, http.StatusConflict, err)
			return
		}
		if _, err := planning.ModelWeightsFetch(a.d.Store, a.networks().Resolve, node, m); err != nil {
			writeErr(w, http.StatusConflict, err)
			return
		}
		ref := store.FileRef{ModelID: m.ID, StorageID: storage.ID, NodeID: node.ID}
		current, err := a.modelFileAtForRequest(r.Context(), ref)
		if err == nil && current.State == proto.MFSyncing {
			writeProductError(w, http.StatusConflict, ErrorPeerSyncActive, "cancel the active peer sync before starting public download", nil)
			return
		}
		// Every preparation names a new transfer, which would restart a
		// download already under way; asking again leaves that one running.
		if err == nil && current.Acquisition == proto.ModelAcquireDownload && store.TransferUnderWay(current) {
			if err := a.d.Store.SetDownloadDeployment(current.ID, current.TransferID, 0); err != nil {
				writeStoreErr(w, err)
				return
			}
			continue
		}
		if _, err := a.d.Store.PrepareModelDownload(ref, relPath(m)); err != nil {
			var occupied *store.ModelFilePathOccupiedError
			if errors.As(err, &occupied) {
				writeErr(w, http.StatusConflict, deployment.ModelFilePathProductError(err))
			} else {
				writeErr(w, http.StatusInternalServerError, err)
			}
			return
		}
		if a.d.NodeSync != nil {
			if err := a.d.NodeSync.SyncNode(node.UUID); err != nil {
				writeErr(w, http.StatusServiceUnavailable, err)
				return
			}
		}
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "downloading"})
}

// downloadIntoShared downloads a model once into a shared storage through the
// selected node, or the first online writer for older clients.
func (a *apiHandlers) downloadIntoShared(w http.ResponseWriter, m *store.Model, storage *store.Storage, writerUUID string) {
	started, err := a.deployments().StartSharedDownloadOn(m, storage, writerUUID)
	if err != nil {
		writeUseCaseErr(w, err)
		return
	}
	if started == nil {
		writeJSON(w, http.StatusOK, map[string]string{"status": "present"})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "downloading", "writer": started.UUID})
}

type locationRequest struct {
	StorageID uint   `json:"storage_id"`
	NodeUUID  string `json:"node_uuid,omitempty"`
}

func (a *apiHandlers) locationRef(ctx context.Context, tenantID, modelID uint, loc locationRequest) (store.FileRef, error) {
	ref := store.FileRef{ModelID: modelID, StorageID: loc.StorageID}
	if strings.TrimSpace(loc.NodeUUID) != "" {
		node, err := a.nodeForContext(ctx, strings.TrimSpace(loc.NodeUUID), store.GrantActionUse)
		if err != nil {
			return ref, err
		}
		ref.NodeID = node.ID
	}
	if ref.StorageID == 0 {
		return ref, productError(ErrorFieldInvalid, "storage_id is required", map[string]any{"field": "storage_id", "detail": "storage_id is required"})
	}
	return ref, nil
}

// copyModel copies a model's files between two locations.
func (a *apiHandlers) copyModel(w http.ResponseWriter, r *http.Request) {
	if a.d.ModelTransfers == nil {
		writeProductError(w, http.StatusServiceUnavailable, ErrorModelSyncUnavailable, "model copy is not configured", nil)
		return
	}
	modelID := parseUint(chi.URLParam(r, "id"))
	var req struct {
		Source       locationRequest `json:"source"`
		Target       locationRequest `json:"target"`
		RateLimitKiB *int            `json:"rate_limit_kib_s"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	src, err := a.locationRef(r.Context(), requestTenantID(r.Context()), modelID, req.Source)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	dst, err := a.locationRef(r.Context(), requestTenantID(r.Context()), modelID, req.Target)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if src.StorageID == dst.StorageID {
		storage, err := a.storageForRequest(r, src.StorageID)
		if err != nil {
			writeStoreErr(w, err)
			return
		}
		if proto.StorageShared(storage.Type) || src.NodeID == dst.NodeID {
			writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "source and target are the same location", map[string]any{"field": "target", "detail": "source and target are the same location"})
			return
		}
	}
	rate := -1
	if req.RateLimitKiB != nil {
		if *req.RateLimitKiB < 0 {
			writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "rate_limit_kib_s must be non-negative", map[string]any{"field": "rate_limit_kib_s", "detail": "rate_limit_kib_s must be non-negative"})
			return
		}
		rate = *req.RateLimitKiB
	}
	var mf *store.ModelFile
	mf, err = a.d.ModelTransfers.CopyForTenant(r.Context(), requestTenantID(r.Context()), modelID, src, dst, rate)
	if err != nil {
		err = deployment.ModelFilePathProductError(err)
		if errors.Is(err, store.ErrStorageDisabled) || errors.Is(err, store.ErrStorageNotWritable) || errors.Is(err, store.ErrNotFound) {
			writeStoreErr(w, err)
			return
		}
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"state": mf.State, "acquisition": mf.Acquisition, "message": mf.Message})
}

// evictModelNode removes a model's files from one node: its copy in a local
// storage, or its cache entry of an nfs_cache storage.
func (a *apiHandlers) evictModelNode(w http.ResponseWriter, r *http.Request) {
	modelID := parseUint(chi.URLParam(r, "id"))
	if modelID == 0 {
		writeProductError(w, http.StatusBadRequest, ErrorModelIDInvalid, "invalid model id", nil)
		return
	}
	if _, err := a.modelForRequest(r.Context(), modelID); err != nil {
		writeStoreErr(w, err)
		return
	}
	node, err := a.nodeForRequest(r, chi.URLParam(r, "uuid"), store.GrantActionManage)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, err)
		} else {
			writeErr(w, http.StatusBadRequest, err)
		}
		return
	}
	storage, err := a.localStorageForNode(requestTenantID(r.Context()), modelID, node, storageRefFromQuery(r))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if !store.NodeFilesDeletable(storage) {
		writeStorageWriteErr(w, storage, store.ErrStorageDisabled)
		return
	}
	ref := store.FileRef{ModelID: modelID, StorageID: storage.ID, NodeID: node.ID}
	mf, err := a.modelFileAtForRequest(r.Context(), ref)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if mf != nil && registeredDirectory(mf) && mf.State == proto.MFDeleting {
		a.resumeDirectoryDeletion(w, r, mf)
		return
	}
	if mf != nil && registeredDirectory(mf) {
		release, err := a.reserveDirectoryDeletion(mf, storage)
		if err != nil {
			writeModelDirectoryForgetError(w, err)
			return
		}
		defer release()
	}
	if err := a.d.Store.CheckModelFileEviction(ref); err != nil {
		if errors.Is(err, store.ErrReferenced) {
			writeModelFileReferenced(w, err)
		} else if errors.Is(err, store.ErrCacheDeletionPending) {
			writeStoreErr(w, err)
		} else {
			writeErr(w, http.StatusInternalServerError, err)
		}
		return
	}
	filesRetained := false
	if mf != nil && registeredDirectory(mf) {
		canDelete, err := a.mayDeleteDirectory(r.Context(), node.UUID, mf.Path, 0)
		if err != nil {
			writeErr(w, http.StatusConflict, err)
			return
		}
		filesRetained = !canDelete
		release, err := a.reserveInspectedDirectory(mf)
		if err != nil {
			writeModelDirectoryForgetError(w, err)
			return
		}
		defer release()
		if err := a.d.Store.CheckInspectedModelFile(*mf); err != nil {
			writeModelDirectoryForgetError(w, err)
			return
		}
	}
	if mf != nil && registeredDirectory(mf) && !filesRetained {
		a.finishDirectoryDeletion(w, r, mf, store.DirectoryDeletionTarget{NodeID: node.ID})
		return
	}
	if mf != nil && mf.State == proto.MFSyncing && a.d.ModelTransfers != nil {
		if _, err := a.d.ModelTransfers.CancelForTenant(r.Context(), requestTenantID(r.Context()), modelID, node.UUID); err != nil {
			writeErr(w, http.StatusConflict, err)
			return
		}
	}
	if mf != nil && !filesRetained && a.d.CallNode != nil {
		_, err := a.d.CallNode(r.Context(), node.UUID, proto.RPCModelEvict, map[string]string{"path": mf.Path})
		if err != nil {
			writeErr(w, http.StatusConflict, err)
			return
		}
	}
	var result store.ModelFileEviction
	if mf != nil && registeredDirectory(mf) {
		err = a.d.Store.ForgetInspectedModelFile(*mf)
		result = store.ModelFileEviction{LogicalBytes: mf.SizeBytes, PhysicalBytes: mf.Downloaded}
	} else {
		result, err = a.d.Store.EvictModelFile(ref)
	}
	if err != nil {
		writeModelDirectoryForgetError(w, err)
		return
	}
	if filesRetained {
		result.PhysicalBytes = 0
	}
	writeJSON(w, http.StatusOK, struct {
		store.ModelFileEviction
		FilesRetained bool `json:"files_retained,omitempty"`
	}{ModelFileEviction: result, FilesRetained: filesRetained})
}

// deleteModelInStorage removes a model from a shared storage: the one copy
// every node reads, and, for nfs_cache, every node's cache of it. Another
// aiseed using the same storage is warned about and needs force.
func (a *apiHandlers) deleteModelInStorage(w http.ResponseWriter, r *http.Request) {
	modelID := parseUint(chi.URLParam(r, "id"))
	storageID := parseUint(chi.URLParam(r, "storage_id"))
	tenantID := requestTenantID(r.Context())
	allowed, err := a.d.Store.TenantHasResourceAction(tenantID, store.ResourceTypeStorage, storageID, store.GrantActionManage, time.Now().UTC())
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if !allowed {
		writeErr(w, http.StatusNotFound, store.ErrNotFound)
		return
	}
	force := r.URL.Query().Get("force") == "1" || strings.EqualFold(r.URL.Query().Get("force"), "true")
	if force && !a.requireManagementAdmin(w, r) {
		return
	}
	storage, err := a.d.Store.StorageByID(storageID)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if !proto.StorageShared(storage.Type) {
		writeProductError(w, http.StatusBadRequest, ErrorStorageTypeInvalid, "a local storage's files are deleted per node", nil)
		return
	}
	ref := store.FileRef{ModelID: modelID, StorageID: storage.ID}
	row, err := a.modelFileAtForRequest(r.Context(), ref)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if row.HasDirectoryDeletionIntent() {
		a.resumeDirectoryDeletion(w, r, row)
		return
	}
	release, err := a.reserveDirectoryDeletion(row, storage)
	if err != nil {
		writeModelDirectoryForgetError(w, err)
		return
	}
	defer release()
	if err := a.d.Store.StorageAcceptsWrites(storage); err != nil {
		writeStorageWriteErr(w, storage, err)
		return
	}
	// The storage's copy and, for nfs_cache, every node's cache of it: an
	// instance reads the cache, not the authoritative row.
	if err := a.d.Store.CheckModelFilesInStorage(modelID, storage.ID); err != nil {
		if errors.Is(err, store.ErrReferenced) {
			writeModelFileReferenced(w, err)
		} else if errors.Is(err, store.ErrCacheDeletionPending) {
			writeStoreErr(w, err)
		} else {
			writeErr(w, http.StatusInternalServerError, err)
		}
		return
	}
	if err := a.d.Store.CheckSharedModelRemovalPaths(*row); err != nil {
		writeModelDirectoryForgetError(w, err)
		return
	}
	peers, err := a.storagePeers(r.Context(), storage, false)
	if err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	var inUse []map[string]any
	for _, peer := range peers {
		if peer.Fresh {
			inUse = append(inUse, map[string]any{"id": peer.ID, "name": peer.Name, "last_seen_seconds": peer.LastSeenSeconds})
		}
	}
	if len(inUse) > 0 && !force {
		writeProductError(w, http.StatusConflict, ErrorStorageSharedByOtherControlPlanes,
			"other aiseed installations use this storage; delete with force to remove the files anyway",
			map[string]any{"control_planes": inUse, "storage": storage.Name})
		return
	}
	node, err := a.storageWriteNode(r.Context(), storage)
	if err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	state, err := a.d.Store.StorageNodeStateFor(storage.ID, node.ID)
	if err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	host, ok := store.SharedHostPath(state.Path, row.Path)
	if !ok {
		writeProductError(w, http.StatusConflict, ErrorModelPathRequired, "invalid model directory path", nil)
		return
	}
	target := store.DirectoryDeletionTarget{NodeID: node.ID, Storage: *storage, Root: state.Path, TenantID: tenantID}
	if registeredDirectory(row) {
		canDelete, err := a.mayDeleteDirectory(r.Context(), node.UUID, host, storage.ID)
		if err != nil {
			writeErr(w, http.StatusConflict, err)
			return
		}
		release, err := a.reserveInspectedDirectory(row)
		if err != nil {
			writeModelDirectoryForgetError(w, err)
			return
		}
		defer release()
		if err := a.d.Store.CheckInspectedModelFile(*row); err != nil {
			writeModelDirectoryForgetError(w, err)
			return
		}
		if !canDelete {
			if err := a.d.Store.ForgetInspectedModelFile(*row); err != nil {
				writeModelDirectoryForgetError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"deleted": row.Path, "size_bytes": int64(0), "files_retained": true})
			return
		}
		a.finishDirectoryDeletion(w, r, row, target)
		return
	}
	releaseFile, err := a.reserveInspectedDirectory(row)
	if err != nil {
		writeModelDirectoryForgetError(w, err)
		return
	}
	defer releaseFile()
	a.finishDirectoryDeletion(w, r, row, target)
}

func (a *apiHandlers) storageWriteNode(ctx context.Context, storage *store.Storage) (*store.Node, error) {
	if a.d.CallNode == nil {
		return nil, productError(ErrorNodeRPCUnavailable, "node RPC is not configured", nil)
	}
	return a.pickStorageNodeForTenant(ctx, storage, true, nil)
}
