package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/internal/server/storageremount"
	"aiseed.ai/aiseed/internal/server/store"
)

// fillStorageCaches loads shared/reference facts once for all rendered nodes.
// On read failure leave cache absent; unknown must never masquerade as zero.
func (a *apiHandlers) fillStorageCaches(out *dto.Storage, storage *store.Storage, nodes []store.Node) {
	a.fillStorageCachesForTenant(out, storage, nodes, 0)
}

func (a *apiHandlers) fillStorageCachesForTenant(out *dto.Storage, storage *store.Storage, nodes []store.Node, tenantID uint) {
	if storage.Type != proto.StorageNFSCache {
		return
	}
	ids := make([]uint, 0, len(nodes))
	byUUID := map[string]*store.Node{}
	for i := range nodes {
		ids = append(ids, nodes[i].ID)
		byUUID[nodes[i].UUID] = &nodes[i]
	}
	var entries map[uint][]store.NodeCacheEntry
	var err error
	if tenantID != 0 {
		entries, err = a.d.Store.NodeCacheEntriesForNodesForTenant(storage.ID, ids, tenantID)
	} else {
		entries, err = a.d.Store.NodeCacheEntriesForNodes(storage.ID, ids)
	}
	if err != nil {
		return
	}
	// Admission reserves the complete size of transfers. The displayed cache
	// usage instead follows model-file details: only bytes already downloaded
	// count until a file is ready. Load these facts once for the entire fleet.
	var files []store.ModelFile
	if tenantID != 0 {
		files, err = a.d.Store.ModelFilesInStorageForTenant(storage.ID, tenantID)
	} else {
		files, err = a.d.Store.ModelFilesInStorage(storage.ID)
	}
	if err != nil {
		return
	}
	bytesByFile := make(map[uint]int64, len(files))
	for _, file := range files {
		size := file.Downloaded
		if file.Ready() {
			size = file.SizeBytes
		}
		bytesByFile[file.ID] = max(size, 0)
	}
	targets, err := a.d.Store.StorageNodes(storage.ID)
	if err != nil {
		return
	}
	ops, err := a.d.Store.CacheOperations(storage.ID)
	if err != nil {
		return
	}
	byNode := map[uint]store.StorageCacheOperation{}
	for _, op := range ops {
		byNode[op.NodeID] = op
	}
	policy := a.d.Store.StoragePolicy()
	fill := func(status *dto.StorageNodeStatus) {
		node := byUUID[status.NodeUUID]
		if node == nil {
			return
		}
		op := byNode[node.ID]
		in, known, applies := store.CacheBudget(storage, node, targets, entries[node.ID], policy, op.DiskInvalidatedAt)
		if !known {
			status.CacheTotalBytes = 0
			status.CacheAvailableBytes = 0
		}
		cache := &dto.StorageNodeCache{LimitBytes: in.CapBytes, State: "satisfied"}
		hasProtected := false
		for _, e := range entries[node.ID] {
			size, exists := bytesByFile[e.ID]
			if !exists {
				// A concurrent removal invalidated this projection; do not
				// render a missing observation as zero bytes.
				return
			}
			cache.UsedBytes += size
			if e.Evictable() {
				cache.ReclaimableBytes += size
			} else {
				hasProtected = true
				cache.ProtectedBytes += size
			}
		}
		needsCleanup, refusal := store.CacheBudgetStatus(in)
		switch {
		case !applies:
			cache.State, cache.Reason = "unavailable", "storage_unavailable"
		case status.State == "offline":
			cache.State, cache.Reason = "offline", "node_offline"
		case status.State != proto.StorageStateReady:
			cache.State, cache.Reason = "unavailable", "storage_not_ready"
		case op.State == "failed":
			cache.State, cache.Reason, cache.Message = "failed", "cleanup_failed", op.Error
		case op.State == "running":
			cache.State = "running"
		case !cachePathMatches(storage, targets, node, status.CachePath):
			cache.State, cache.Reason = "pending", "directory_unverified"
		case !known:
			cache.State, cache.Reason = "pending", "disk_unverified"
		case op.Mode == "clear" && op.State == "completed" && op.Error == store.CacheOperationProtectedEntriesRemain && hasProtected:
			cache.State, cache.Reason = "blocked", "cache_full_in_use"
		case op.State == "pending":
			cache.State = "pending"
		case needsCleanup:
			cache.State, cache.Reason = "pending", "cleanup_required"
		case refusal != "":
			cache.State, cache.Reason = "blocked", refusal
		}
		if op.State == "waiting" && cache.State == "pending" && op.Error != "" {
			cache.Message = op.Error
		}
		status.Cache = cache
	}
	for i := range out.Nodes.All {
		fill(&out.Nodes.All[i])
	}
	for i := range out.Nodes.Problems {
		fill(&out.Nodes.Problems[i])
	}
}

func cachePathMatches(storage *store.Storage, targets []store.StorageNode, node *store.Node, actual string) bool {
	expected := storage.CachePath
	for _, t := range targets {
		if t.NodeID == node.ID && t.CachePath != "" {
			expected = t.CachePath
		}
	}
	return expected != "" && actual != "" && filepath.Clean(expected) == filepath.Clean(actual)
}

// storageCheckMountOptions is the id of the check that a node's mount of a
// storage has the storage's options now (ADR 0099).
const storageCheckMountOptions = "mount_options"

// mountOptionsCheck compares what a node reported it mounted a storage with
// against the storage's options now, with the agent's defaults: both sides
// go through storagerules.EffectiveMountOptions (Storage.ComparableMountOptions), so a storage whose options
// were never changed is never reported outdated. state is the node's last
// report, nil when it has none; existing is a node that uses a mount already
// there, which the agent neither mounts nor unmounts.
func mountOptionsCheck(storage *store.Storage, existing, online bool, state *store.StorageNodeState) dto.StorageNodeCheck {
	check := dto.StorageNodeCheck{ID: storageCheckMountOptions}
	skip := func(code, fallback string) dto.StorageNodeCheck {
		check.Status, check.Message = proto.CheckSkip, &dto.ProductMessage{Code: code, Message: fallback}
		return check
	}
	switch {
	case (storage.Type != proto.StorageNFS && storage.Type != proto.StorageNFSCache) || existing:
		check.Status = proto.CheckNA
		return check
	case !online:
		return skip(messages.CheckStorageMountOptionsNodeOffline, "the node is offline; only its last report is known")
	case state == nil || state.State != proto.StorageStateReady:
		return skip(messages.CheckStorageMountOptionsNotMounted, "the storage is not mounted on the node")
	case state.MountOptions == "":
		return skip(messages.CheckStorageMountOptionsUnknown, "the node did not report the options it mounted the storage with")
	}
	wanted, err := storage.ComparableMountOptions()
	if errors.Is(err, store.ErrMountOptionsTooLong) {
		// Saved before the options were limited: what a node could report
		// would be cut off, so there is nothing to compare with.
		return skip(messages.CheckStorageMountOptionsUnknown, err.Error())
	}
	if err != nil {
		// The storage's options were validated when saved; a rule tightened
		// since leaves nothing to compare with.
		return skip(messages.CheckStorageMountOptionsUnknown, "the storage's mount options are not valid any more: "+err.Error())
	}
	if state.MountOptions == wanted {
		check.Status = proto.CheckPass
		return check
	}
	check.Status = proto.CheckWarn
	check.Message = &dto.ProductMessage{Code: messages.CheckStorageMountOptionsOutdated,
		Params:  map[string]any{"mounted": state.MountOptions, "wanted": wanted},
		Message: fmt.Sprintf("the node mounted the storage with %s; its options are now %s", state.MountOptions, wanted)}
	return check
}

// fillRemount sets can_remount and remount_blocked on the node rows of a
// storage's detail. nodes are the nodes storageDTO rendered the rows from;
// the live readers are read once for the storage.
func (a *apiHandlers) fillRemount(out *dto.Storage, nodes []store.Node) {
	readers, err := a.d.Store.LiveReadersByNode(out.ID)
	if err != nil {
		return // the rows stay without an answer rather than a wrong one
	}
	ids := make(map[string]uint, len(nodes))
	for i := range nodes {
		ids[nodes[i].UUID] = nodes[i].ID
	}
	var nodeIDs []uint
	for _, id := range ids {
		nodeIDs = append(nodeIDs, id)
	}
	transfers, err := a.d.Store.StorageTransferUsersByNode(out.ID, nodeIDs)
	if err != nil {
		return
	}
	fill := func(rows []dto.StorageNodeStatus) {
		for i := range rows {
			row := &rows[i]
			check := storageremount.Check{}
			for _, c := range row.Checks {
				if c.ID == storageCheckMountOptions {
					check = remountCheck(c)
				}
			}
			check.Transfers = transfers[ids[row.NodeUUID]]
			blocked := storageremount.Decide(check, row.State != "offline", a.nodeHasCap(row.NodeUUID, proto.CapStorageRemount), readers[ids[row.NodeUUID]])
			can := blocked == nil
			row.CanRemount, row.RemountBlocked = &can, remountMessage(blocked)
		}
	}
	fill(out.Nodes.Problems)
	fill(out.Nodes.All)
}

func remountCheck(check dto.StorageNodeCheck) storageremount.Check {
	out := storageremount.Check{Status: check.Status}
	if check.Message != nil {
		out.Code = check.Message.Code
	}
	return out
}

func remountMessage(refusal *storageremount.Refusal) *dto.ProductMessage {
	if refusal == nil {
		return nil
	}
	return &dto.ProductMessage{Code: refusal.Code, Params: refusal.Params, Message: refusal.Message}
}

// clearStorageCache evicts an nfs_cache storage's unused node caches, on one
// node or on all; caches an instance or an active deployment reads stay.
func (a *apiHandlers) clearStorageCache(w http.ResponseWriter, r *http.Request) {
	row, err := a.storageForRequest(r, parseUint(chi.URLParam(r, "id")))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if row.Type != proto.StorageNFSCache {
		writeProductError(w, http.StatusBadRequest, ErrorStorageTypeInvalid, "only an nfs_cache storage has node caches", nil)
		return
	}
	nodes, err := a.d.Store.NodesForStorage(row)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	// A storage's applicability is platform-wide metadata; cache mutation still
	// requires the active tenant's manage grant on the serving node.
	visible := nodes[:0]
	for i := range nodes {
		if node, grantErr := a.nodeForContext(r.Context(), nodes[i].UUID, store.GrantActionManage); grantErr == nil {
			visible = append(visible, *node)
		} else if !errors.Is(grantErr, store.ErrNotFound) {
			writeErr(w, http.StatusInternalServerError, grantErr)
			return
		}
	}
	nodes = visible
	only := strings.TrimSpace(r.URL.Query().Get("node_uuid"))
	if a.d.CallNode == nil {
		writeProductError(w, http.StatusServiceUnavailable, ErrorNodeRPCUnavailable, "node RPC is not configured", nil)
		return
	}
	var freed int64
	removed := 0
	failures := []map[string]string{}
	tenantID := requestTenantID(r.Context())
	if tenantID == 0 {
		writeErr(w, http.StatusConflict, store.ErrTenantContextRequired)
		return
	}
	matched := only == ""
	for i := range nodes {
		node := &nodes[i]
		if only != "" && node.UUID != only {
			continue
		}
		matched = true
		if a.d.Online != nil && !a.d.Online(node.UUID) {
			// An offline node with nothing cached here has nothing to clear;
			// failing on it would stop a switch the server would accept.
			entries, err := a.d.Store.NodeCacheEntriesForTenant(row.ID, node.ID, tenantID)
			if err == nil {
				var pending []store.ModelFile
				pending, err = a.d.Store.PendingCacheDeletionsForTenant(row.ID, node.ID, tenantID)
				if err == nil && len(entries) == 0 && len(pending) == 0 {
					continue
				}
			}
			message := "node is offline"
			if err != nil {
				message = err.Error()
			}
			failures = append(failures, map[string]string{"node_uuid": node.UUID, "node_name": node.DisplayName(), "message": message})
			continue
		}
		func() {
			release, reserved := a.d.Store.TryEvictNodeCache(node.ID)
			if !reserved {
				failures = append(failures, map[string]string{"node_uuid": node.UUID, "node_name": node.DisplayName(), "message": "cache is being prepared for a launch; retry later"})
				return
			}
			defer release()
			entries, err := a.d.Store.NodeCacheEntriesForTenant(row.ID, node.ID, tenantID)
			if err != nil {
				failures = append(failures, map[string]string{"node_uuid": node.UUID, "node_name": node.DisplayName(), "message": err.Error()})
				return
			}
			pending, err := a.d.Store.PendingCacheDeletionsForTenant(row.ID, node.ID, tenantID)
			if err != nil {
				failures = append(failures, map[string]string{"node_uuid": node.UUID, "node_name": node.DisplayName(), "message": err.Error()})
				return
			}
			ids := make([]uint, 0, len(entries)+len(pending))
			for _, entry := range entries {
				if entry.Evictable() {
					ids = append(ids, entry.ID)
				}
			}
			for _, file := range pending {
				ids = append(ids, file.ID)
			}
			for _, id := range ids {
				file, err := a.d.Store.ModelFileByIDForTenant(id, tenantID)
				if err != nil {
					failures = append(failures, map[string]string{"node_uuid": node.UUID, "node_name": node.DisplayName(), "message": err.Error()})
					continue
				}
				if err := a.d.Store.InvalidateCacheDisk(row.ID, node.ID); err != nil {
					failures = append(failures, map[string]string{"node_uuid": node.UUID, "node_name": node.DisplayName(), "message": err.Error()})
					continue
				}
				file, err = a.d.Store.BeginCacheDeletion(file)
				if err != nil {
					failures = append(failures, map[string]string{"node_uuid": node.UUID, "node_name": node.DisplayName(), "message": err.Error()})
					continue
				}
				ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
				raw, err := a.d.CallNode(ctx, node.UUID, proto.RPCCacheEvict, map[string]string{"path": file.Path, "eviction_id": file.TransferID})
				cancel()
				if err == nil {
					var result struct {
						Removed    bool   `json:"removed"`
						Path       string `json:"path"`
						EvictionID string `json:"eviction_id"`
					}
					if decodeErr := json.Unmarshal(raw, &result); decodeErr != nil || !result.Removed || result.Path != filepath.Clean(file.Path) || result.EvictionID != file.TransferID {
						err = errors.New("node did not confirm cache removal")
					}
				}
				if err != nil {
					failures = append(failures, map[string]string{"node_uuid": node.UUID, "node_name": node.DisplayName(), "message": err.Error()})
					continue
				}
				if err := a.d.Store.InvalidateCacheDisk(row.ID, node.ID); err != nil {
					failures = append(failures, map[string]string{"node_uuid": node.UUID, "node_name": node.DisplayName(), "message": err.Error()})
					continue
				}
				if a.d.Store.CompleteCacheDeletion(file) == nil {
					freed += max(file.SizeBytes, file.Downloaded)
					removed++
				} else {
					failures = append(failures, map[string]string{"node_uuid": node.UUID, "node_name": node.DisplayName(), "message": "cache index deletion failed"})
				}
			}
		}()
	}
	if !matched {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "node is unknown or outside storage scope", nil)
		return
	}
	body := map[string]any{"removed": removed, "freed_bytes": freed, "failed": failures}
	if len(failures) == 0 {
		writeJSON(w, http.StatusOK, body)
		return
	}
	// A failed clear is a product error too, so a client shows why. The body
	// keeps the counts and the per-file failures it always returned; the
	// error counts nodes, since one node can fail on several files.
	failedNodes := map[string]bool{}
	for _, f := range failures {
		failedNodes[f["node_uuid"]] = true
	}
	first := failures[0]
	params := map[string]any{"failed": len(failedNodes), "node": first["node_name"]}
	body["code"] = messages.ErrorStorageCacheClearFailed
	body["error"] = fmt.Sprintf("cache could not be cleared on %d node(s); first %s: %s", len(failedNodes), first["node_name"], first["message"])
	body["params"] = params
	w.Header().Set(usageErrorHeader, messages.ErrorStorageCacheClearFailed)
	noteProductError(w, messages.ErrorStorageCacheClearFailed, params)
	writeJSON(w, http.StatusConflict, body)
}

func (a *apiHandlers) listProblemStorages(w http.ResponseWriter, r *http.Request) {
	tenantID := requestTenantID(r.Context())
	if tenantID == 0 {
		// Do not load the platform-wide status snapshot before the request has
		// selected a tenant. The ordinary storage list rejects the same missing
		// context; the filtered path must not briefly read all tenants either.
		writeProductError(w, http.StatusConflict, ErrorTenantContextRequired, "tenant context required", nil)
		return
	}
	facts, err := a.d.Store.StorageStatusFactsForTenant(tenantID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	visible, err := a.storagesForRequest(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	nodes := facts.Nodes
	byID := make(map[uint]int, len(facts.Storages))
	for i := range facts.Storages {
		byID[facts.Storages[i].ID] = i
	}
	out := make([]dto.Storage, 0, len(visible))
	for i := range visible {
		row := &visible[i]
		factIndex, ok := byID[row.ID]
		if !ok {
			continue
		}
		factRow := &facts.Storages[factIndex]
		status := dto.Storage{Nodes: dto.StorageNodes{Problems: []dto.StorageNodeStatus{}}}
		a.fillStorageNodeStatuses(&status, factRow, nodes, facts.Targets[row.ID], facts.States[row.ID], false)
		if storageHasProblems(status) {
			out = append(out, a.storageDTOWithFactsForTenant(factRow, nodes, facts.Targets[row.ID], facts.States[row.ID], false, tenantID))
		}
	}
	writeJSON(w, http.StatusOK, dto.NewList(out))
}
