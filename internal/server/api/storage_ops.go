package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/internal/server/planning"
	"aiseed.ai/aiseed/internal/server/storageremount"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/version"
)

// Storage operations that reach a node: probing a definition, the control
// plane heartbeats on a shared storage, clearing node caches, and the per-node
// disk usage view, plus the platform-wide storage settings.

func (a *apiHandlers) probeStorage(w http.ResponseWriter, r *http.Request) {
	var req dto.StorageProbeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	// Without a named node the probe runs on any online node: the form has
	// not saved its targets yet. This trial does not establish access from
	// any other node.
	row := &store.Storage{Name: "probe", Type: strings.TrimSpace(req.Type), Path: strings.TrimSpace(req.Path),
		Export: strings.TrimSpace(req.Export), MountOptions: strings.TrimSpace(req.MountOptions), AllNodes: true}
	// A shared storage the form has not given a path yet is tried where a
	// create would mount it.
	if name := strings.TrimSpace(req.Name); row.Path == "" && proto.StorageShared(row.Type) && name != "" {
		row.Path = store.DefaultMountPoint(name)
	}
	if err := validateStorage(row); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := a.validateStoragePaths(row, nil); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	result, err := a.probeOnNode(r.Context(), requestTenantID(r.Context()), req.NodeUUID, row, []store.StorageNode{{Existing: req.Existing}})
	if err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// probeOnNode runs storage.probe on the named node, or on the first online
// node the storage would apply to.
func (a *apiHandlers) probeOnNode(ctx context.Context, tenantID uint, nodeUUID string, row *store.Storage, targets []store.StorageNode) (dto.StorageProbeResult, error) {
	if a.d.CallNode == nil {
		return dto.StorageProbeResult{}, productError(ErrorNodeRPCUnavailable, "node RPC is not configured", nil)
	}
	node, err := a.probeNode(tenantID, nodeUUID, row, targets)
	if err != nil {
		return dto.StorageProbeResult{}, err
	}
	existing := false
	for _, target := range targets {
		if target.NodeID == node.ID || target.NodeID == 0 {
			existing = existing || target.Existing
		}
	}
	params := proto.StorageProbeParams{Type: row.Type, Path: row.Path, Export: row.Export, MountOptions: row.MountOptions, Existing: existing}
	callCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	raw, err := a.d.CallNode(callCtx, node.UUID, proto.RPCStorageProbe, params)
	if err != nil {
		return dto.StorageProbeResult{}, wrapProductError(ErrorStorageProbeFailed, "probe on "+nodeDisplayName(node)+" failed: "+err.Error(), map[string]any{"node": node.UUID}, err)
	}
	var result proto.StorageProbeResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return dto.StorageProbeResult{}, err
	}
	checkedAt := time.Now().UTC()
	target := row.Path
	// Only a new NFS mount probes the export; existing mounts and directory
	// storage are checked through the configured node path.
	if !existing && (row.Type == proto.StorageNFS || row.Type == proto.StorageNFSCache) {
		target = row.Export
	}
	return dto.StorageProbeResult{
		Target: target, CheckedAt: &checkedAt,
		NodeUUID: node.UUID, NodeName: nodeDisplayName(node), OK: result.OK, Reason: result.Reason,
		Message: result.Message, Output: result.Output, Version: result.Version, Options: result.Options,
		Readable: result.Readable, Writable: result.Writable, TotalBytes: result.TotalBytes, AvailableBytes: result.AvailableBytes,
	}, nil
}

func (a *apiHandlers) probeNode(tenantID uint, nodeUUID string, row *store.Storage, targets []store.StorageNode) (*store.Node, error) {
	if tenantID == 0 {
		return nil, store.ErrTenantContextRequired
	}
	if uuid := strings.TrimSpace(nodeUUID); uuid != "" {
		node, err := a.nodeForTenantID(uuid, tenantID, store.GrantActionUse)
		if err != nil {
			return nil, err
		}
		if a.d.Online != nil && !a.d.Online(node.UUID) {
			return nil, productError(ErrorStorageProbeFailed, "the probe node is offline", map[string]any{"node": uuid})
		}
		return node, nil
	}
	var nodes []store.Node
	var err error
	nodes, err = a.d.Store.FleetNodesForTenant(tenantID)
	if err != nil {
		return nil, err
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
	for i := range nodes {
		node := &nodes[i]
		if a.d.Online != nil && !a.d.Online(node.UUID) {
			continue
		}
		if row.AllNodes || len(targets) == 0 {
			return node, nil
		}
		labels, _ := store.NodeLabels(node.Labels)
		for _, target := range targets {
			if target.NodeID == node.ID {
				return node, nil
			}
			if target.NodeID == 0 && target.LabelKey != "" {
				if value, ok := labels[target.LabelKey]; ok && (target.LabelValue == "" || target.LabelValue == value) {
					return node, nil
				}
			}
		}
	}
	return nil, productError(ErrorStorageProbeFailed, "no online node to probe on", nil)
}

// onlineStorageNodes are the connected nodes a storage is ready on - the ones
// it is writable from when write is set - in node id order: the nodes an
// action on a shared storage can run through (planning.OnlineStorageNodes).
func (a *apiHandlers) onlineStorageNodes(row *store.Storage, write bool) ([]*store.Node, error) {
	return planning.OnlineStorageNodes(a.d.Store, a.d.Online, row, write)
}

// pickStorageNode is planning.PickStorageNode over the connected nodes.
func (a *apiHandlers) pickStorageNode(row *store.Storage, write bool, accept func(*store.Node) bool) (*store.Node, error) {
	return planning.PickStorageNode(a.d.Store, a.d.Online, row, write, accept)
}

// pickStorageNodeForTenant keeps the storage scope selected by planning while
// applying the active tenant's node grant to the selected serving node.
func (a *apiHandlers) pickStorageNodeForTenant(ctx context.Context, row *store.Storage, write bool, accept func(*store.Node) bool) (*store.Node, error) {
	action := store.GrantActionRead
	if write {
		action = store.GrantActionManage
	}
	return a.pickStorageNode(row, write, func(node *store.Node) bool {
		if _, err := a.nodeForContext(ctx, node.UUID, action); err != nil {
			return false
		}
		return accept == nil || accept(node)
	})
}

// storagePeers refreshes this control plane's heartbeat on a shared storage
// and lists the other control planes using it. remove deletes the heartbeat.
func (a *apiHandlers) storagePeers(ctx context.Context, row *store.Storage, remove bool) ([]dto.StorageControlPlane, error) {
	writers, err := a.onlineStorageNodes(row, true)
	if err != nil {
		return nil, err
	}
	visible := writers[:0]
	for _, node := range writers {
		if checked, grantErr := a.nodeForContext(ctx, node.UUID, store.GrantActionRead); grantErr == nil {
			visible = append(visible, checked)
		} else if !errors.Is(grantErr, store.ErrNotFound) {
			return nil, grantErr
		}
	}
	writers = visible
	return a.storagePeersOn(ctx, row, remove, writers)
}

// storagePeersOn is storagePeers through the first of writers that answers,
// for a caller that read them before the storage's node states went away.
func (a *apiHandlers) storagePeersOn(ctx context.Context, row *store.Storage, remove bool, writers []*store.Node) ([]dto.StorageControlPlane, error) {
	if a.d.CallNode == nil {
		return nil, productError(ErrorNodeRPCUnavailable, "node RPC is not configured", nil)
	}
	var identity store.ControlPlaneIdentity
	if remove {
		var err error
		identity, err = a.d.Store.EnsureControlPlaneIdentity()
		if err != nil {
			return nil, err
		}
	} else {
		identity = a.d.Store.ControlPlaneIdentity()
	}
	var removalErrors error
	for _, node := range writers {
		callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		raw, err := a.d.CallNode(callCtx, node.UUID, proto.RPCStoragePeers, proto.StoragePeersParams{
			StorageID: row.ID, ControlPlaneID: identity.ID, ControlPlaneName: identity.Name, Version: version.Version,
			FreshSeconds: int(store.StorageHeartbeatFresh.Seconds()), Remove: remove,
		})
		cancel()
		if err != nil {
			if remove {
				removalErrors = errors.Join(removalErrors, fmt.Errorf("remove storage heartbeat through node %s: %w", node.UUID, err))
			}
			continue
		}
		var result proto.StoragePeersResult
		if err := json.Unmarshal(raw, &result); err != nil {
			if remove {
				return nil, errors.Join(removalErrors, fmt.Errorf("decode storage heartbeat removal from node %s: %w", node.UUID, err))
			}
			return nil, err
		}
		out := make([]dto.StorageControlPlane, 0, len(result.Peers))
		for _, peer := range result.Peers {
			out = append(out, dto.StorageControlPlane{ID: peer.ID, Name: peer.Name, Version: peer.Version, LastSeenSeconds: peer.LastSeenSeconds, Fresh: peer.Fresh})
		}
		return out, nil
	}
	if removalErrors != nil {
		return nil, removalErrors
	}
	return nil, productError(ErrorStorageNotWritable, "no online node can write to this storage", nil)
}

func (a *apiHandlers) storageControlPlanes(w http.ResponseWriter, r *http.Request) {
	row, err := a.storageForRequest(r, parseUint(chi.URLParam(r, "id")))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if !proto.StorageShared(row.Type) {
		writeJSON(w, http.StatusOK, dto.NewList([]dto.StorageControlPlane{}))
		return
	}
	peers, err := a.storagePeers(r.Context(), row, false)
	if err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.NewList(peers))
}

func (a *apiHandlers) getStorageSettings(w http.ResponseWriter, r *http.Request) {
	identity := a.d.Store.ControlPlaneIdentity()
	defaults := store.DefaultStorageDirs()
	writeJSON(w, http.StatusOK, dto.StorageSettings{ControlPlaneID: identity.ID, ControlPlaneName: identity.Name,
		ReserveFreeBytes: a.d.Store.StoragePolicy().ReserveFreeBytes,
		Defaults:         dto.StorageDefaults{LocalPath: defaults.LocalPath, MountRoot: defaults.MountRoot, CacheRoot: defaults.CacheRoot}})
}

func (a *apiHandlers) patchStorageSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ControlPlaneName *string `json:"control_plane_name"`
		ReserveFreeBytes *int64  `json:"reserve_free_bytes"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.ControlPlaneName != nil {
		if !validateName(w, *req.ControlPlaneName) {
			return
		}
		if _, err := a.d.Store.SetControlPlaneName(*req.ControlPlaneName); err != nil {
			writeProductError(w, http.StatusBadRequest, ErrorStorageNameInvalid, err.Error(), nil)
			return
		}
	}
	if req.ReserveFreeBytes != nil {
		policy := a.d.Store.StoragePolicy()
		policy.ReserveFreeBytes = *req.ReserveFreeBytes
		if err := a.d.Store.SetStoragePolicy(policy); err != nil {
			writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, err.Error(), map[string]any{"field": "reserve_free_bytes", "detail": err.Error()})
			return
		}
	}
	a.getStorageSettings(w, r)
}

// storageUsage combines control-plane managed bytes with each node's statfs
// snapshot of its models disk. A shared storage is one row of its own and is
// not counted on any node.
func (a *apiHandlers) storageUsage(w http.ResponseWriter, r *http.Request) {
	nodes, err := a.d.Store.FleetNodesForTenant(requestTenantID(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	modelBytesByNode, imageBytesByNode, err := a.d.Store.NodeDiskUsageForTenant(requestTenantID(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]dto.StorageNodeUsage, 0, len(nodes))
	for i := range nodes {
		node := &nodes[i]
		modelBytes, imageBytes := modelBytesByNode[node.ID], imageBytesByNode[node.ID]
		var paths []proto.PathUsage
		_ = json.Unmarshal([]byte(node.PathUsage), &paths)
		total, available := modelsDiskUsage(paths)
		used := max(total-available, 0)
		other := max(used-modelBytes-imageBytes, 0)
		managed := make([]dto.ManagedPathUsage, 0, len(paths))
		for _, p := range paths {
			managed = append(managed, dto.ManagedPathUsage{Kind: p.Kind, StorageID: p.StorageID, Path: p.Path, TotalBytes: p.TotalBytes, AvailableBytes: p.AvailableBytes})
		}
		out = append(out, dto.StorageNodeUsage{NodeUUID: node.UUID, Hostname: node.Hostname, CapacityKnown: total > 0, ObservedAt: node.PathUsageObservedAt, TotalBytes: total, AvailableBytes: available, UsedBytes: used, ModelBytes: modelBytes, ImageBytes: imageBytes, OtherBytes: other, PathUsage: managed})
	}
	writeJSON(w, http.StatusOK, dto.NewList(out))
}

// modelsDiskUsage is the node's models disk: the models entry an agent
// reports. It never falls through to the docker data root, which is a
// different filesystem on most nodes.
func modelsDiskUsage(paths []proto.PathUsage) (int64, int64) {
	for _, p := range paths {
		if p.Kind == "models" && p.TotalBytes > 0 {
			return p.TotalBytes, p.AvailableBytes
		}
	}
	return 0, 0
}

func storageRefFromQuery(r *http.Request) uint {
	return parseUint(r.URL.Query().Get("storage_id"))
}

// remountStorage remounts a storage on the requested nodes and answers every
// node, in the order asked.
func (a *apiHandlers) remountStorage(w http.ResponseWriter, r *http.Request) {
	var req dto.StorageRemountRequest
	if !decodeStrictJSONBody(w, r, &req) {
		return
	}
	storage, err := a.storageForRequest(r, parseUint(chi.URLParam(r, "id")))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if detail := storageremount.InvalidNodes(req.NodeUUIDs); detail != "" {
		writeProductError(w, http.StatusBadRequest, messages.ErrorFieldInvalid, "node_uuids: "+detail,
			map[string]any{"field": "node_uuids", "detail": detail})
		return
	}
	service := storageremount.Service{
		Nodes:   remountReader{a: a, storage: storage},
		Call:    a.d.CallNode,
		Capable: a.nodeHasCap,
	}
	results, err := service.Remount(r.Context(), storage.ID, req.NodeUUIDs)
	switch {
	case errors.Is(err, storageremount.ErrNoNodeRPC):
		writeProductError(w, http.StatusServiceUnavailable, ErrorNodeRPCUnavailable, "node RPC is not configured", nil)
		return
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := dto.StorageRemountResponse{Results: make([]dto.StorageRemountResult, len(results))}
	for i, res := range results {
		out.Results[i] = dto.StorageRemountResult{NodeUUID: res.NodeUUID, Remounted: res.Remounted,
			MountOptions: res.MountOptions, Error: remountMessage(res.Error)}
	}
	writeJSON(w, http.StatusOK, out)
}

// remountReader reads, for one storage, what the remount decision needs about
// each named node: the same rows and the same mount-options check the detail
// page shows, read again when the request is answered.
type remountReader struct {
	a       *apiHandlers
	storage *store.Storage
}

func (r remountReader) RemountNodes(storageID uint, uuids []string) (map[string]storageremount.Node, error) {
	if storageID != r.storage.ID {
		return nil, errors.New("remount reader asked about another storage")
	}
	st := r.a.d.Store
	nodes, err := st.NodesByUUID(uuids)
	if err != nil {
		return nil, err
	}
	targets, err := st.StorageNodes(storageID)
	if err != nil {
		return nil, err
	}
	var nodeIDs []uint
	for _, node := range nodes {
		nodeIDs = append(nodeIDs, node.ID)
	}
	rows, err := st.StorageNodeStatesForNodes(storageID, nodeIDs)
	if err != nil {
		return nil, err
	}
	states := make(map[uint]store.StorageNodeState, len(rows))
	for _, state := range rows {
		states[state.NodeID] = state
	}
	readers, err := st.LiveReadersBySelectedNodes(storageID, nodeIDs)
	if err != nil {
		return nil, err
	}
	transfers, err := st.StorageTransferUsersByNode(storageID, nodeIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]storageremount.Node, len(nodes))
	for _, node := range nodes {
		view := r.a.nodeConnectionView(node)
		onNode, applies := store.StorageOnNode(r.storage, targets, &view)
		facts := storageremount.Node{Applies: applies, Name: nodeDisplayName(&view)}
		if applies {
			facts.Online = view.State != store.NodeStateOffline && view.State != store.NodeStateConnecting
			var reported *store.StorageNodeState
			if state, ok := states[node.ID]; ok {
				reported = &state
			}
			facts.Check = remountCheck(mountOptionsCheck(r.storage, onNode.Existing, facts.Online, reported))
			facts.Check.Transfers = transfers[node.ID]
			facts.Readers = readers[node.ID]
		}
		out[node.UUID] = facts
	}
	return out, nil
}
