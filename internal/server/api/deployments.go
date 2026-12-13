package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"aiseed.ai/aiseed/internal/server/deploy"
	"aiseed.ai/aiseed/internal/server/deployment"
	"aiseed.ai/aiseed/internal/server/store"
)

// ---- deployments ----

func (a *apiHandlers) cloneDeployment(w http.ResponseWriter, r *http.Request) {
	id := parseUint(chi.URLParam(r, "id"))
	original, err := a.d.Store.GetDeployment(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	clone := *original
	clone.ID = 0
	clone.Name = original.Name + "-clone"
	clone.ServedName = withServedNameSuffix(original.ServedName)
	clone.State = store.DeployActive
	clone.DesiredSleep = 0
	clone.CreatedAt = time.Time{}
	clone.UpdatedAt = time.Time{}
	var override struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&override); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(override.Name) != "" {
		clone.Name = strings.TrimSpace(override.Name)
		clone.ServedName = clone.Name
	}
	if !validateName(w, clone.Name) || !validateTextField(w, "served_name", clone.ServedName, deployment.MaxNameRunes) {
		return
	}
	// A clone is a new deployment: host access the original states is
	// judged by the current security setting without edit retention (ADR 0095).
	if err := a.deployments().CheckClonedHostAccess(original); err != nil {
		writeUseCaseErr(w, err)
		return
	}
	var created *store.Deployment
	// The copy runs where the original may: its requirements are rows of
	// their own, which copying the row does not carry.
	reqs, err := a.d.Store.DeploymentRequirements(original.ID)
	if err == nil {
		created, err = a.d.Store.CreateDeploymentWithRequirements(&clone, reqs)
	}
	if err != nil {
		writeUseCaseErr(w, deployment.CreateRowError(err))
		return
	}
	writeJSON(w, http.StatusCreated, a.deploymentDTO(created, true))
}

func (a *apiHandlers) getDeployment(w http.ResponseWriter, r *http.Request) {
	id := parseUint(chi.URLParam(r, "id"))
	dep, err := a.d.Store.GetDeployment(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	insts, err := a.d.Store.InstancesForDeployment(dep.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	rows, err := deployment.NewStoreRowsWithConnections(a.d.Store, a.d.Preparation, a.d.Online).WithImageTransfers(dep, len(insts))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	rows, err = rows.WithTemplateImage(dep)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, a.deploymentDTOWithInstances(rows, dep, true, insts))
}

func (a *apiHandlers) setRoutingPolicy(w http.ResponseWriter, r *http.Request) {
	id := parseUint(chi.URLParam(r, "id"))
	dep, err := a.d.Store.GetDeployment(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	var body struct {
		RoutingPolicy string `json:"routing_policy"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	policy := deploy.NormalizeRoutingPolicy(body.RoutingPolicy)
	if !deploy.ValidRoutingPolicy(policy) {
		writeProductError(w, http.StatusBadRequest, ErrorRoutingPolicyInvalid, "routing_policy is invalid", map[string]any{"routing_policy": policy})
		return
	}
	if err := a.d.Store.SetDeploymentRoutingPolicy(dep.ID, policy); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	dep.RoutingPolicy = policy
	writeJSON(w, http.StatusOK, a.deploymentDTO(dep, true))
}

func (a *apiHandlers) stopDeployment(w http.ResponseWriter, r *http.Request) {
	id := parseUint(chi.URLParam(r, "id"))
	if err := a.d.Store.SetDeploymentState(id, store.DeployStopped); err != nil {
		switch {
		case errors.Is(err, store.ErrStateChanged):
			writeProductError(w, http.StatusConflict, ErrorDeploymentDeleting, "the deployment is being deleted", nil)
		case errors.Is(err, store.ErrNotFound):
			writeErr(w, http.StatusNotFound, err)
		default:
			writeErr(w, http.StatusInternalServerError, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "stopping"})
}

func (a *apiHandlers) deleteDeployment(w http.ResponseWriter, r *http.Request) {
	id := parseUint(chi.URLParam(r, "id"))
	dep, err := a.d.Store.GetDeployment(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if r.URL.Query().Get("force") == "true" {
		// A force delete guarantees that the CONTROL-PLANE record goes away,
		// even when the node is unreachable. It must still give the node a
		// chance to tear the container down on the way out: sending nothing
		// left the container running with its GPU allocated and no deployment
		// left to explain it (measured at 37.4 GiB), and nothing would ever
		// reap it.
		//
		// The node is told by re-syncing its desired state, which is the
		// existing mechanism for this: agent-side SetDesiredFull walks the
		// instances it had and tears down every one that is no longer in the
		// desired set. That has to happen AFTER the row is gone, or the
		// re-sync would still be describing the deployment as live. It is
		// best-effort and not waited on - that is what force means - so an
		// unreachable node is logged and the delete proceeds regardless.
		nodeUUIDs := map[string]bool{}
		if insts, err := a.d.Store.InstancesForDeployment(id); err == nil {
			for _, inst := range insts {
				if node, err := a.d.Store.NodeByID(inst.NodeID); err == nil && node.UUID != "" {
					nodeUUIDs[node.UUID] = true
				}
			}
		}
		if err := a.d.Store.DeleteDeployment(id); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		for uuid := range nodeUUIDs {
			if err := a.d.NodeSync.SyncNode(uuid); err != nil && a.d.Log != nil {
				a.d.Log.Warn("force delete: could not re-sync node to reap the container",
					"deployment", id, "node", uuid, "err", err)
			}
		}
		// Its managed directories go the way an ordinary delete's do (ADR 0077).
		if releaser, ok := a.d.NodeSync.(interface{ ReleaseDeploymentDirs(uint) int }); ok && deploy.SnapshotDeclaresManagedDirs(dep.CatalogSelectionSnapshot) {
			releaser.ReleaseDeploymentDirs(id)
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
		return
	}
	if dep.State != store.DeployDeleting {
		if err := a.d.Store.SetDeploymentState(id, store.DeployDeleting); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeErr(w, http.StatusNotFound, err)
			} else {
				writeErr(w, http.StatusInternalServerError, err)
			}
			return
		}
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "deleting"})
}

// evaluate previews the assembled vllm command line for the deploy form.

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

func (a *apiHandlers) refreshDeploymentImageSources(w http.ResponseWriter, r *http.Request) {
	// Accept an absent body or one empty object; no write parameters are defined.
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	var body json.RawMessage
	if err := dec.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		writeJSONBodyError(w, err)
		return
	}
	if len(body) > 0 && !bytes.Equal(bytes.TrimSpace(body), []byte("{}")) {
		var empty struct{}
		strict := json.NewDecoder(bytes.NewReader(body))
		strict.DisallowUnknownFields()
		if err := strict.Decode(&empty); err != nil || bytes.Equal(bytes.TrimSpace(body), []byte("null")) {
			writeJSONBodyError(w, err)
			return
		}
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		writeJSONBodyError(w, err)
		return
	}
	refreshed, err := a.deployments().RefreshImageSources(parseUint(chi.URLParam(r, "id")))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if errors.Is(err, store.ErrStateChanged) {
		writeProductError(w, http.StatusConflict, ErrorDeploymentChanged, "the deployment changed while its image sources were refreshed; reload it", nil)
		return
	}
	if err != nil {
		writeUseCaseErr(w, err)
		return
	}
	a.operatorEvent(r, refreshed.Deployment.ID, store.EventDeploymentImageSourcesRefreshed, map[string]any{"before": strings.Join(refreshed.Before, ", "), "after": strings.Join(refreshed.After, ", ")})
	writeJSON(w, http.StatusOK, a.deploymentDTO(refreshed.Deployment, true))
}
