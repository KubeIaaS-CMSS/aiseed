package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"aiseed.ai/aiseed/internal/server/deployment"
	"aiseed.ai/aiseed/internal/server/store"
)

// takeoverRequest is POST /deployments/{id}/takeover's body: the deployment
// this one takes the served name from.
type takeoverRequest struct {
	FromDeploymentID uint `json:"from_deployment_id"`
}

// takeoverDeployment moves another deployment's served name onto this one:
// the replacement of a serving deployment keeps the public model name and
// the keys scoped to it, so its callers and their tokens change nothing
// (ADR 0094). The source keeps running without a name, manageable from the
// console until the operator deletes it; handing the name back is the same
// call in reverse. The move is one store transaction; the readiness check
// here is advisory, so a takeover answers what the gateway would answer the
// moment after — a target without a ready replica is refused instead of
// taking the name into silence.
func (a *apiHandlers) takeoverDeployment(w http.ResponseWriter, r *http.Request) {
	to, err := a.d.Store.GetDeployment(parseUint(chi.URLParam(r, "id")))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	var req takeoverRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.FromDeploymentID == 0 {
		writeProductError(w, http.StatusBadRequest, ErrorTakeoverSourceRequired, "the request must name the deployment the name is taken from", map[string]any{"field": "from_deployment_id"})
		return
	}
	if req.FromDeploymentID == to.ID {
		writeProductError(w, http.StatusBadRequest, ErrorTakeoverSelf, "a deployment cannot take over its own served name", nil)
		return
	}
	from, err := a.d.Store.GetDeployment(req.FromDeploymentID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	// The target must be able to answer the name the moment it moves: active
	// with at least one replica the gateway would route to, the predicate
	// ready_replicas reports.
	if to.State != store.DeployActive {
		writeProductError(w, http.StatusConflict, ErrorTakeoverTargetNotReady, "only an active deployment with a ready replica can take over a served name", map[string]any{"state": string(to.State)})
		return
	}
	insts, err := a.d.Store.InstancesForDeployment(to.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	rows := deployment.NewStoreRowsWithConnections(a.d.Store, a.d.Preparation, a.d.Online)
	view, err := newReplicaView(rows, to, insts)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if deployment.FactsOf(rows, view.ReplicaView, insts).Ready < 1 {
		writeProductError(w, http.StatusConflict, ErrorTakeoverTargetNotReady, "the deployment has no ready replica to answer the name with; start or wake one first", map[string]any{"state": string(to.State)})
		return
	}
	name, _, err := a.d.Store.TransferServedName(from.ID, to.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, err)
		return
	case errors.Is(err, store.ErrTakeoverNoName):
		writeProductError(w, http.StatusConflict, ErrorTakeoverSourceNoName, "the source deployment has no served name to give", map[string]any{"deployment": from.Name})
		return
	case errors.Is(err, store.ErrStateChanged):
		writeProductError(w, http.StatusConflict, ErrorDeploymentDeleting, "a deployment being deleted cannot take part in a takeover", nil)
		return
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	a.operatorEvent(r, to.ID, store.EventServedNameTakenOver, map[string]any{"served_name": name, "from_deployment": from.Name})
	a.operatorEvent(r, from.ID, store.EventServedNameHandedOver, map[string]any{"served_name": name, "to_deployment": to.Name})
	updated, err := a.d.Store.GetDeployment(to.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, a.deploymentDTO(updated, true))
}
