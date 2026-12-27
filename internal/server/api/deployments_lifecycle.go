package api

import (
	"aiseed.ai/aiseed/internal/server/deployment"
	"encoding/json"
	"errors"
	"github.com/go-chi/chi/v5"
	"io"
	"net/http"
)

func (a *apiHandlers) startDeployment(w http.ResponseWriter, r *http.Request) {
	result, err := a.deployments().Lifecycle(r.Context(), parseUint(chi.URLParam(r, "id")), deployment.ActionStart, "")
	if err != nil {
		writeLifecycleErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, a.deploymentDTO(result.Deployment, true))
}

type restartRequest struct {
	Strategy string `json:"strategy,omitempty"`
}

func (a *apiHandlers) restartDeployment(w http.ResponseWriter, r *http.Request) {
	// Keep the existing single-resource contract: lookup precedes body validation.
	id := parseUint(chi.URLParam(r, "id"))
	if _, err := a.deploymentForRequest(r.Context(), id); err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	var req restartRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	result, err := a.deployments().Lifecycle(r.Context(), id, deployment.ActionRestart, req.Strategy)
	if err != nil {
		writeLifecycleErr(w, err)
		return
	}
	a.recordLifecycleEvent(r, id, result)
	writeJSON(w, http.StatusAccepted, a.deploymentDTO(result.Deployment, true))
}

func (a *apiHandlers) recordLifecycleEvent(r *http.Request, id uint, result *deployment.LifecycleResult) {
	if result.EventCode != "" {
		a.operatorEvent(r, id, result.EventCode, result.EventParams)
	}
}
