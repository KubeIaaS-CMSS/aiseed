package api

import (
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/store"
)

// A historical display name cannot prove current access. Resolve UUIDs
// and instance placement for the page, then project both the references
// and the raw event parameters through the same grant check.
func (a *apiHandlers) historyNodes(tenantID uint, events []store.InstanceEvent, params []map[string]any) ([][]dto.SchedulingHistoryNode, error) {
	var nodeUUIDs, instanceUUIDs []string
	for i, ev := range events {
		p := params[i]
		if ids := store.EventNodeUUIDs(p); len(ids) > 0 {
			nodeUUIDs = append(nodeUUIDs, ids...)
		} else if node, _ := p["node"].(string); node != "" {
			nodeUUIDs = append(nodeUUIDs, node)
		} else if p["nodes"] == nil {
			instanceUUIDs = append(instanceUUIDs, store.EventInstances(ev.InstanceUUID, p)...)
		}
	}
	byUUID, byInstance, err := a.d.Store.EventNodeRefsForTenant(tenantID, nodeUUIDs, instanceUUIDs)
	if err != nil {
		return nil, err
	}
	out := make([][]dto.SchedulingHistoryNode, len(events))
	for i, ev := range events {
		var refs []dto.SchedulingHistoryNode
		add := func(ref dto.SchedulingHistoryNode) {
			for _, have := range refs {
				if have == ref {
					return
				}
			}
			refs = append(refs, ref)
		}
		known := func(uuid string) bool {
			ref, ok := byUUID[uuid]
			if ok {
				add(dto.SchedulingHistoryNode{UUID: ref.UUID, Name: ref.Name})
			}
			return ok
		}
		p := params[i]
		ids := store.EventNodeUUIDs(p)
		node, _ := p["node"].(string)
		legacy := p["nodes"] != nil
		delete(p, "nodes")
		delete(p, "node")
		delete(p, store.EventParamNodeUUIDs)
		switch {
		case len(ids) > 0:
			var visible []string
			for _, uuid := range ids {
				if known(uuid) {
					visible = append(visible, uuid)
				}
			}
			if len(visible) > 0 {
				p[store.EventParamNodeUUIDs] = visible
			}
		case node != "":
			if known(node) {
				p["node"] = node
			}
		case !legacy:
			for _, instance := range store.EventInstances(ev.InstanceUUID, params[i]) {
				if ref, ok := byInstance[instance]; ok {
					add(dto.SchedulingHistoryNode{UUID: ref.UUID, Name: ref.Name})
				}
			}
		}
		out[i] = refs
	}
	return out, nil
}
