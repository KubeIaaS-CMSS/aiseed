package api

import (
	"encoding/json"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/store"
)

func (a *apiHandlers) patchStorageNodeOverrides(w http.ResponseWriter, r *http.Request) {
	id := parseUint(chi.URLParam(r, "id"))
	storage, err := a.storageForRequest(r, id)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if storage.Type != proto.StorageNFSCache {
		writeProductError(w, http.StatusBadRequest, ErrorStorageTypeInvalid, "only an nfs_cache storage has cache overrides", nil)
		return
	}
	var req dto.StorageNodeOverridesRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		writeProductError(w, http.StatusBadRequest, ErrorStorageTargetsRequired, "request must contain one JSON object", nil)
		return
	}
	if len(req.NodeUUIDs) == 0 || (!req.CachePath.Present && !req.CacheMaxBytes.Present) {
		writeProductError(w, http.StatusBadRequest, ErrorStorageTargetsRequired, "choose nodes and at least one cache field", nil)
		return
	}
	patch := store.StorageNodeOverridePatch{SetCacheMaxBytes: req.CacheMaxBytes.Present, CacheMaxBytes: req.CacheMaxBytes.Value}
	if patch.CacheMaxBytes != nil && *patch.CacheMaxBytes < 0 {
		writeProductError(w, http.StatusBadRequest, ErrorStorageCacheLimitNegative, "cache_max_bytes must be non-negative", nil)
		return
	}
	if req.CachePath.Present {
		value := ""
		if req.CachePath.Value != nil {
			value = strings.TrimSpace(*req.CachePath.Value)
			if value == "" {
				writeProductError(w, http.StatusBadRequest, ErrorStoragePathRequired, "use null to inherit the cache directory", nil)
				return
			}
		}
		if value != "" && !path.IsAbs(value) {
			writeProductError(w, http.StatusBadRequest, ErrorStoragePathInvalid, "paths must be absolute", map[string]any{"path": value})
			return
		}
		patch.CachePath = &value
		if value != "" {
			if err := a.validateStoragePaths(&store.Storage{CachePath: value}, nil); err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
		}
	}
	seen := map[string]bool{}
	nodeIDs := make([]uint, 0, len(req.NodeUUIDs))
	nodeUUIDs := make([]string, 0, len(req.NodeUUIDs))
	for _, raw := range req.NodeUUIDs {
		uuid := strings.TrimSpace(raw)
		if uuid == "" || seen[uuid] {
			writeProductError(w, http.StatusBadRequest, ErrorStorageTargetsRequired, "node UUIDs must be unique and nonempty", nil)
			return
		}
		seen[uuid] = true
		node, err := a.nodeForRequest(r, uuid, store.GrantActionManage)
		if err != nil {
			writeProductError(w, http.StatusBadRequest, ErrorStorageTargetsRequired, "unknown node "+uuid, map[string]any{"node": uuid})
			return
		}
		nodeIDs = append(nodeIDs, node.ID)
		nodeUUIDs = append(nodeUUIDs, node.UUID)
	}
	updated, err := a.d.Store.PatchStorageNodeOverrides(id, nodeIDs, patch)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	a.syncNodesIfOnline(nodeUUIDs...)
	nodes, err := a.d.Store.NodesForStorageStatus()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, a.storageDTOForTenant(updated, nodes, true, requestTenantID(r.Context())))
}

// These states provide neither a readable copy nor an unfinished operation to
// preserve. Display and deletion pass the same source policy to their queries.
var storageRemovalExcludedStates = []string{
	proto.MFMissing, proto.MFAbsent, proto.MFFailed,
	proto.MFDownloadRequired, proto.MFInsufficientDisk,
}

func (a *apiHandlers) storageRemovalScope(id uint) ([]uint, *store.StorageInUseError, error) {
	return a.storageRemovalScopeForTenant(id, 0)
}

func (a *apiHandlers) storageRemovalScopeForTenant(id, tenantID uint) ([]uint, *store.StorageInUseError, error) {
	var refs store.StorageModelReferences
	var err error
	if tenantID != 0 {
		refs, err = a.d.Store.StorageModelReferencesForTenant(id, tenantID, storageRemovalExcludedStates)
	} else {
		refs, err = a.d.Store.StorageModelReferences(id, storageRemovalExcludedStates)
	}
	if err != nil {
		return nil, nil, err
	}
	keep := make(map[uint]bool)
	for _, modelID := range refs.OtherModelIDs {
		keep[modelID] = true
	}
	models := slices.DeleteFunc(refs.ModelIDs, func(id uint) bool { return keep[id] })
	inUse := refs.DirectUsers
	for _, user := range refs.ModelUsers {
		if !keep[user.ModelID] {
			inUse.DeploymentIDs = append(inUse.DeploymentIDs, user.ID)
		}
	}
	slices.Sort(inUse.DeploymentIDs)
	inUse.DeploymentIDs = slices.Compact(inUse.DeploymentIDs)
	return models, &inUse, nil
}

// syncStorageNodes resends the desired state to every node a storage applies
// to; storage changes are rare, so a full state sync is the whole protocol.
func (a *apiHandlers) syncStorageNodes(row *store.Storage) {
	nodes, err := a.d.Store.NodesForStorage(row)
	if err != nil {
		return
	}
	syncNodes := make([]string, 0, len(nodes))
	for _, node := range nodes {
		syncNodes = append(syncNodes, node.UUID)
	}
	a.requestSyncNodes(syncNodes)
}

func (a *apiHandlers) syncNodes(nodes []store.Node) {
	uuids := make([]string, 0, len(nodes))
	for _, node := range nodes {
		uuids = append(uuids, node.UUID)
	}
	a.requestSyncNodes(uuids)
}

// storageForRequest applies the active tenant's storage grant before a
// handler can inspect or mutate a storage. Missing tenant context is rejected.
func (a *apiHandlers) storageForRequest(r *http.Request, id uint) (*store.Storage, error) {
	return a.d.Store.StorageByIDForTenant(id, requestTenantID(r.Context()))
}

func (a *apiHandlers) storagesForRequest(r *http.Request) ([]store.Storage, error) {
	return a.d.Store.ListStoragesForTenant(requestTenantID(r.Context()))
}
