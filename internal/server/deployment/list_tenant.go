package deployment

import (
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/store"
)

// ForTenant projects a shared list snapshot onto one tenant without reading
// the full deployment/instance tables again. Platform node facts remain in
// the projection; only tenant-owned deployment rows and their descendants are
// selected.
func (l *ListRows) ForTenant(tenantID uint) *ListRows {
	if l == nil {
		return nil
	}
	out := *l
	out.models = make(map[uint]*store.Model)
	for id, m := range l.models {
		if tenantID != 0 && m != nil && m.TenantID == tenantID {
			out.models[id] = m
		}
	}
	out.deploymentRows = make([]store.Deployment, 0, len(l.deploymentRows))
	ids := make(map[uint]struct{}, len(l.deploymentRows))
	for _, dep := range l.deploymentRows {
		if tenantID != 0 && dep.TenantID == tenantID {
			out.deploymentRows = append(out.deploymentRows, dep)
			ids[dep.ID] = struct{}{}
		}
	}
	out.instanceRows = make([]store.Instance, 0, len(l.instanceRows))
	for _, inst := range l.instanceRows {
		if _, ok := ids[inst.DeploymentID]; ok {
			out.instanceRows = append(out.instanceRows, inst)
		}
	}
	out.deployments = make(map[uint]*store.Deployment, len(out.deploymentRows))
	for i := range out.deploymentRows {
		out.deployments[out.deploymentRows[i].ID] = &out.deploymentRows[i]
	}
	out.instancesByDeployment = make(map[uint][]store.Instance, len(ids))
	for _, inst := range out.instanceRows {
		out.instancesByDeployment[inst.DeploymentID] = append(out.instancesByDeployment[inst.DeploymentID], inst)
	}
	filterEvents := func(src map[uint]store.InstanceEvent) map[uint]store.InstanceEvent {
		dst := make(map[uint]store.InstanceEvent, len(src))
		for id, event := range src {
			if _, ok := ids[id]; ok {
				dst[id] = event
			}
		}
		return dst
	}
	out.scheduleEvents = filterEvents(l.scheduleEvents)
	out.latest = filterEvents(l.latest)
	out.reqs = make(map[uint]map[string][]string, len(ids))
	for id, req := range l.reqs {
		if _, ok := ids[id]; ok {
			out.reqs[id] = req
		}
	}
	out.gaveUp = make(map[string]bool)
	for _, inst := range out.instanceRows {
		if l.gaveUp[inst.UUID] {
			out.gaveUp[inst.UUID] = true
		}
	}
	out.reads = make(map[uint][]dto.InstanceModelFile)
	for _, inst := range out.instanceRows {
		for _, read := range l.reads[inst.ID] {
			if out.Model(read.ModelID) != nil {
				out.reads[inst.ID] = append(out.reads[inst.ID], read)
			}
		}
	}
	out.states = &listStates{}
	out.fresh = nil
	return &out
}
