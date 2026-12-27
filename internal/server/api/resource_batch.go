package api

import (
	"errors"
	"net/http"
	"net/url"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/deployment"
	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/internal/server/store"
)

func modelBatchCapabilities() dto.BatchCapabilities {
	return dto.BatchCapabilities{MaxItems: deployment.MaxBatchItems, Actions: []string{"delete"}}
}
func deploymentBatchCapabilities() dto.BatchCapabilities {
	return dto.BatchCapabilities{MaxItems: deployment.MaxBatchItems, Actions: []string{deployment.ActionStart, deployment.ActionStop, deployment.ActionRestart, deployment.ActionDelete}, RestartStrategies: []string{deployment.RestartRolling, deployment.RestartAll}, DefaultRestartStrategy: deployment.RestartRolling}
}

func batchSelectionError() error {
	return messages.NewProductError(messages.ErrorBatchSelectionInvalid, "provide either IDs or a current filter, selecting between 1 and 100 resources", map[string]any{"maximum": deployment.MaxBatchItems})
}

func decodeBatch(w http.ResponseWriter, r *http.Request, action string) (dto.BatchRequest, bool) {
	var req dto.BatchRequest
	if !decodeStrictJSONBody(w, r, &req) {
		return req, false
	}
	if (req.IDs == nil) == (req.Filter == nil) {
		writeErr(w, http.StatusBadRequest, batchSelectionError())
		return req, false
	}
	if action == deployment.ActionRestart {
		strategy, err := deployment.RestartStrategy(req.Strategy)
		if err != nil {
			writeUseCaseErr(w, err)
			return req, false
		}
		req.Strategy = strategy
	} else if req.Strategy != "" {
		writeErr(w, http.StatusBadRequest, listFilterError("strategy", req.Strategy))
		return req, false
	}
	return req, true
}

// batchFilterRequest feeds the list parsers the same typed predicates. It
// carries no pagination or sorting: filter selection is one list snapshot.
func batchFilterRequest(r *http.Request, f *dto.BatchFilter) *http.Request {
	values := url.Values{}
	for key, value := range map[string]string{"q": f.Q, "source": f.Source, "operation": f.Operation, "presence": f.Presence, "source_id": f.SourceID, "state": f.State, "node": f.Node} {
		if value != "" {
			values.Set(key, value)
		}
	}
	clone := r.Clone(r.Context())
	u := *r.URL
	u.RawQuery = values.Encode()
	clone.URL = &u
	return clone
}

func (a *apiHandlers) modelBatchIDs(r *http.Request, req dto.BatchRequest) ([]uint, error) {
	if req.Filter == nil {
		return deployment.BatchSelectionIDs(req.IDs)
	}
	if req.Filter.State != "" || req.Filter.Node != "" {
		return nil, batchSelectionError()
	}
	query, filter, order, err := parseModelListQuery(batchFilterRequest(r, req.Filter))
	if err != nil {
		return nil, err
	}
	models, err := a.modelsForRequest(r.Context())
	if err != nil {
		return nil, err
	}
	matches := modelsMatching(a.modelDTOs(models), query, filter, order)
	ids := make([]uint, 0, min(len(matches), deployment.MaxBatchItems+1))
	for _, model := range matches {
		ids = append(ids, model.ID)
		if len(ids) > deployment.MaxBatchItems {
			break
		}
	}
	return deployment.BatchSelectionIDs(ids)
}

func (a *apiHandlers) deploymentBatchIDs(r *http.Request, req dto.BatchRequest) ([]uint, error) {
	if req.Filter == nil {
		return deployment.BatchSelectionIDs(req.IDs)
	}
	f := req.Filter
	if f.Source != "" || f.SourceID != "" || f.Operation != "" || f.Presence != "" {
		return nil, batchSelectionError()
	}
	request := batchFilterRequest(r, f)
	query, err := parseListQuery(request, deploymentListStates)
	if err != nil {
		return nil, err
	}
	nodes, err := listValues(request, "node", nil)
	if err != nil {
		return nil, err
	}
	rows, deps, _, err := a.listRowsForContext(r.Context())
	if err != nil {
		return nil, err
	}
	states := rows.States()
	ids := make([]uint, 0, min(len(deps), deployment.MaxBatchItems+1))
	for i := range deps {
		if deploymentNodeMatches(rows, &deps[i], nodes) && deploymentMatches(rows, states, &deps[i], query) {
			ids = append(ids, deps[i].ID)
			if len(ids) > deployment.MaxBatchItems {
				break
			}
		}
	}
	return deployment.BatchSelectionIDs(ids)
}

// Selection parsing failures are client errors. Snapshot reads can fail
// independently of the request and keep their server error classification.
func batchSelectionStatus(err error) int {
	var product *messages.ProductError
	if errors.As(err, &product) {
		switch product.Code() {
		case messages.ErrorBatchSelectionInvalid, ErrorListPageInvalid, ErrorListFilterInvalid:
			return http.StatusBadRequest
		}
	}
	return useCaseStatus(err)
}

func lifecycleStatus(err error) int {
	if errors.Is(err, store.ErrNotFound) {
		return http.StatusNotFound
	}
	return useCaseStatus(err)
}
func writeLifecycleErr(w http.ResponseWriter, err error) { writeErr(w, lifecycleStatus(err), err) }

func batchMessage(status int, err error) *dto.ProductMessage {
	if err == nil {
		return nil
	}
	code, params := messages.HTTPErrorCode(status, err)
	return &dto.ProductMessage{Code: code, Params: params, Message: err.Error()}
}

func (a *apiHandlers) batchModelsDelete(w http.ResponseWriter, r *http.Request) {
	a.modelBatch(w, r, false)
}
func (a *apiHandlers) previewBatchModelsDelete(w http.ResponseWriter, r *http.Request) {
	a.modelBatch(w, r, true)
}
func (a *apiHandlers) modelBatch(w http.ResponseWriter, r *http.Request, preview bool) {
	req, ok := decodeBatch(w, r, deployment.ActionDelete)
	if !ok {
		return
	}
	ids, err := a.modelBatchIDs(r, req)
	if err != nil {
		writeErr(w, batchSelectionStatus(err), err)
		return
	}
	service := a.deployments()
	if preview {
		items := make([]dto.BatchItem, 0, len(ids))
		for _, id := range ids {
			model, err := service.CheckModelRegistrationDeletion(r.Context(), id)
			item := dto.BatchItem{ID: id, Status: "eligible"}
			if model != nil {
				item.Name = model.Name
				if item.Name == "" {
					item.Name = model.SourceID
				}
			}
			if err != nil {
				item.Status = "ineligible"
				item.Error = batchMessage(lifecycleStatus(err), err)
			}
			items = append(items, item)
		}
		writeJSON(w, http.StatusOK, dto.BatchPreview{BatchCapabilities: modelBatchCapabilities(), Items: items})
		return
	}
	outcomes, err := service.BatchDeleteModelRegistrations(r.Context(), ids)
	if err != nil {
		writeUseCaseErr(w, err)
		return
	}
	items := make([]dto.BatchItem, 0, len(outcomes))
	for _, out := range outcomes {
		items = append(items, dto.BatchItem{ID: out.ID, Status: out.Status, Error: batchMessage(lifecycleStatus(out.Err), out.Err)})
	}
	writeJSON(w, http.StatusOK, dto.BatchResult{Items: items})
}

func (a *apiHandlers) batchDeploymentAction(action string, preview bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, ok := decodeBatch(w, r, action)
		if !ok {
			return
		}
		ids, err := a.deploymentBatchIDs(r, req)
		if err != nil {
			writeErr(w, batchSelectionStatus(err), err)
			return
		}
		service := a.deployments()
		if preview {
			items := make([]dto.BatchItem, 0, len(ids))
			for _, id := range ids {
				dep, err := service.CheckLifecycle(r.Context(), id, action)
				item := dto.BatchItem{ID: id, Status: "eligible"}
				if dep != nil {
					item.Name = dep.Name
				}
				if err != nil {
					item.Status = "ineligible"
					item.Error = batchMessage(lifecycleStatus(err), err)
				}
				items = append(items, item)
			}
			writeJSON(w, http.StatusOK, dto.BatchPreview{BatchCapabilities: deploymentBatchCapabilities(), Items: items})
			return
		}
		outcomes, err := service.BatchLifecycle(r.Context(), ids, action, req.Strategy, func(id uint, result *deployment.LifecycleResult) { a.recordLifecycleEvent(r, id, result) })
		if err != nil {
			writeUseCaseErr(w, err)
			return
		}
		items := make([]dto.BatchItem, 0, len(outcomes))
		for _, out := range outcomes {
			items = append(items, dto.BatchItem{ID: out.ID, Status: out.Status, Error: batchMessage(lifecycleStatus(out.Err), out.Err)})
		}
		writeJSON(w, http.StatusOK, dto.BatchResult{Items: items})
	}
}

func deploymentNodeMatches(rows deployment.Rows, d *store.Deployment, nodes map[string]bool) bool {
	if len(nodes) == 0 {
		return true
	}
	runtimeNodes, _ := deploymentRuntimeNodes(rows, rows.Instances(d.ID))
	for _, node := range runtimeNodes {
		if nodes[node.NodeUUID] {
			return true
		}
	}
	return false
}
