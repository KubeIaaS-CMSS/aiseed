package app

import (
	"errors"
	"net/http"
	"sort"

	"aiseed.ai/aiseed/internal/server/batch"
	"aiseed.ai/aiseed/internal/server/deployment"
	"aiseed.ai/aiseed/internal/server/inferenceapi"
	"aiseed.ai/aiseed/internal/server/planning"
	"aiseed.ai/aiseed/internal/server/store"
)

// batchModels tells the batch service which served names the platform has and
// what each is to a batch. The create check (Lookup) and the list a client
// chooses from (List) both judge a name by nameEntry, so they cannot disagree.
// A deployment's state is the one the deployment list shows
// (deployment.EffectiveStates).
type batchModels struct {
	st *store.Store
	// prep reads model preparation, which tells a deployment whose download
	// failed from one still being prepared; nil reads none.
	prep deployment.ModelPreparation
	// lists is the server's list snapshot List reads; nil reads the rows
	// per call.
	lists *deployment.Lists
}

func (m batchModels) LookupForTenant(tenantID uint, name string) (batch.ModelEntry, error) {
	if tenantID == 0 {
		return batch.ModelEntry{}, store.ErrTenantContextRequired
	}
	rows, err := m.st.DeploymentsServingNameForTenant(name, tenantID)
	if err != nil || len(rows) == 0 {
		return batch.ModelEntry{Name: name}, err
	}
	var insts []store.Instance
	for _, d := range rows {
		own, err := m.st.InstancesForDeploymentForTenant(d.ID, tenantID)
		if err != nil {
			return batch.ModelEntry{Name: name}, err
		}
		insts = append(insts, own...)
	}
	models, err := m.modelsOfTenant(rows, tenantID)
	if err != nil {
		return batch.ModelEntry{Name: name}, err
	}
	entries, err := m.entries(rows, insts, models)
	if err != nil || len(entries) == 0 {
		return batch.ModelEntry{Name: name}, err
	}
	return entries[0], nil
}

func (m batchModels) ListForTenant(tenantID uint) ([]batch.ModelEntry, error) {
	if tenantID == 0 {
		return nil, store.ErrTenantContextRequired
	}
	var rows *deployment.ListRows
	var err error
	if m.lists != nil {
		rows, err = m.lists.Rows()
	} else {
		rows, err = deployment.ReadListRows(m.st, m.prep)
	}
	if err != nil {
		return nil, err
	}
	rows = rows.ForTenant(tenantID)
	deployments, instances := rows.Deployments(), rows.AllInstances()
	byID := make(map[uint]*store.Model)
	for i := range deployments {
		if model := rows.Model(deployments[i].ModelID); model != nil {
			byID[model.ID] = model
		}
	}
	entries, err := m.entriesWith(deployments, instances, byID, rows.States())
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].State != entries[j].State {
			return entries[i].State.Better(entries[j].State)
		}
		return entries[i].Name < entries[j].Name
	})
	return entries, nil
}

func (m batchModels) modelsOfTenant(rows []store.Deployment, tenantID uint) (map[uint]*store.Model, error) {
	out := map[uint]*store.Model{}
	for _, d := range rows {
		if d.ModelID == 0 || out[d.ModelID] != nil {
			continue
		}
		model, err := m.st.GetModelForTenant(d.ModelID, tenantID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out[d.ModelID] = model
	}
	return out, nil
}

// entries are the served names of deployments (none being deleted), one
// entry per name: its best state and the endpoints any of its deployments
// exposes, in no particular order.
func (m batchModels) entries(deployments []store.Deployment, instances []store.Instance, models map[uint]*store.Model) ([]batch.ModelEntry, error) {
	return m.entriesWith(deployments, instances, models, nil)
}

// entriesWith is entries with every deployment's state already worked out
// (ListRows.States); nil works the kept deployments' states out.
func (m batchModels) entriesWith(deployments []store.Deployment, instances []store.Instance, models map[uint]*store.Model, states map[uint]string) ([]batch.ModelEntry, error) {
	var kept []store.Deployment
	for _, d := range deployments {
		if d.ServedName != "" && (d.State == store.DeployActive || d.State == store.DeployStopped) {
			kept = append(kept, d)
		}
	}
	if len(kept) == 0 {
		return nil, nil
	}
	if states == nil {
		if m.lists != nil {
			rows, err := m.lists.Rows()
			if err != nil {
				return nil, err
			}
			states = rows.States()
		} else {
			var err error
			if states, err = deployment.EffectiveStates(m.st, m.prep, kept, instances); err != nil {
				return nil, err
			}
		}
	}
	byDeployment := map[uint][]store.Instance{}
	for _, in := range instances {
		byDeployment[in.DeploymentID] = append(byDeployment[in.DeploymentID], in)
	}
	byName := map[string]*batch.ModelEntry{}
	var order []string
	for i := range kept {
		d := &kept[i]
		e := byName[d.ServedName]
		if e == nil {
			e = &batch.ModelEntry{Name: d.ServedName}
			byName[d.ServedName] = e
			order = append(order, d.ServedName)
		}
		if state := deploymentState(d, states[d.ID], byDeployment[d.ID]); state.Better(e.State) {
			e.State = state
		}
		contract := inferenceapi.ModelContract(models[d.ModelID])
		for _, endpoint := range batch.Endpoints {
			if !e.Serves(endpoint) && inferenceapi.AllowsContractRequest(contract, http.MethodPost, endpoint) {
				e.Endpoints = append(e.Endpoints, endpoint)
			}
		}
	}
	out := make([]batch.ModelEntry, 0, len(order))
	for _, name := range order {
		e := byName[name]
		sort.Slice(e.Endpoints, func(i, j int) bool { return endpointRank(e.Endpoints[i]) < endpointRank(e.Endpoints[j]) })
		out = append(out, *e)
	}
	return out, nil
}

// endpointRank orders endpoints as batch.Endpoints does.
func endpointRank(endpoint string) int {
	for i, e := range batch.Endpoints {
		if e == endpoint {
			return i
		}
	}
	return len(batch.Endpoints)
}

// deploymentState is what one deployment is to a batch, from the state the
// deployment list shows (deployment.EffectiveState): a running deployment
// serves; one the gateway refuses for sleep is woken by a request when one of
// its replicas wakes on request (planning.RequestWakes, the gateway's rule),
// and otherwise every sleep is held.
func deploymentState(d *store.Deployment, state string, insts []store.Instance) batch.ModelState {
	switch state {
	case "running":
		return batch.ModelRunning
	case deployment.StateAsleep, deployment.StateSleeping:
		if planning.RequestWakes(d, insts) {
			return batch.ModelAsleep
		}
		return batch.ModelSleepHeld
	case "offline":
		return batch.ModelOffline
	case "failed":
		return batch.ModelFailed
	case "stopped", deployment.StateDeleting:
		return batch.ModelStopped
	default: // pending, pulling, starting
		return batch.ModelStarting
	}
}
