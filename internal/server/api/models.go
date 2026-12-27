package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/auth"

	"github.com/go-chi/chi/v5"

	"aiseed.ai/aiseed/internal/server/deployment"
	"aiseed.ai/aiseed/internal/server/inferenceapi"
	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/internal/server/modelmeta"
	"aiseed.ai/aiseed/internal/server/store"
)

// listModels answers GET /models. With page or page_size it returns one
// dto.ModelPage (see modelPage); without them, every model the filters match,
// in full with its per-location presence, as the deploy page and scripts read
// it. The filters and order apply either way: a filter never goes unheard.
func (a *apiHandlers) listModels(w http.ResponseWriter, r *http.Request) {
	query, filter, order, err := parseModelListQuery(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	models, err := a.modelsForRequest(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if !query.paged {
		writeJSON(w, http.StatusOK, dto.NewList(modelsMatching(a.modelDTOs(models), query, filter, order)))
		return
	}
	page := modelPage(a.modelDTOs(models), query, filter, order)
	if !canRequestAdminWrite(r) {
		page.Bulk.Actions = []string{}
	}
	writeJSON(w, http.StatusOK, page)
}

func (a *apiHandlers) createModel(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 10<<20)
	var req struct {
		Source          string `json:"source"`
		SourceID        string `json:"source_id"`
		Revision        string `json:"revision"`
		Name            string `json:"name"`
		Arch            string `json:"arch"`
		README          string `json:"readme"`
		ConfigRaw       string `json:"config_raw"`
		WeightBytes     int64  `json:"weight_bytes"`
		LogoData        string `json:"logo_data"`
		BrowserMetadata bool   `json:"browser_metadata"`
		// Force registers a repository its site says it does not have.
		Force bool `json:"force"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if !validateName(w, req.Name) {
		return
	}
	if req.Source == "" {
		req.Source = "huggingface"
	}
	req.Source = strings.ToLower(strings.TrimSpace(req.Source))
	req.SourceID = strings.TrimSpace(req.SourceID)
	req.Revision = strings.TrimSpace(req.Revision)
	// ModelScope uses master as its default branch; accepting Hugging Face's
	// main silently produces an empty file listing and a zero-byte download.
	if req.Source == "modelscope" && strings.EqualFold(req.Revision, "main") {
		req.Revision = "master"
	}
	if req.SourceID == "" {
		writeProductError(w, http.StatusBadRequest, ErrorModelSourceIDRequired, "source_id is required", nil)
		return
	}
	// A repository id names nothing on a plain file server: an HTTP directory
	// model is only well formed with the directory it is served from, and
	// /models/register-url is the one place that directory is read and stored.
	if req.Source == modelmeta.SourceURL {
		writeProductError(w, http.StatusBadRequest, ErrorModelSourceURLRequired,
			"register a model served from an HTTP directory through the directory URL", map[string]any{"source": req.Source})
		return
	}
	if req.Name == "" {
		req.Name = req.SourceID
	}
	if !validateName(w, req.Name) {
		return
	}
	entity := &store.Model{
		Source: req.Source, SourceID: req.SourceID, Revision: req.Revision,
		Name: req.Name, Arch: req.Arch,
	}
	entity.TenantID = requestTenantID(r.Context())
	// A browser can reach Hugging Face through the operator's local proxy even
	// when the control-plane server cannot. Keep that metadata and avoid
	// repeating the remote fetch, which otherwise blocks registration until the
	// server-side network timeout expires.
	var notice *dto.ProductMessage
	if req.BrowserMetadata && strings.EqualFold(req.Source, "huggingface") {
		a.applyClientModelMetadata(r.Context(), entity, req.ConfigRaw, req.WeightBytes, req.README, req.LogoData)
	} else {
		// Best-effort metadata fetch (config.json + weight size) so the estimator
		// works before download. Network failures leave fields unknown, and the
		// answer says why.
		if meta, err := a.deployments().FetchModelMeta(r.Context(), req.Source, req.SourceID, req.Revision, "", ""); err == nil {
			notice = a.metadataNotice(meta, entity)
			// A site that says it has no such repository or revision has
			// nothing to register: the model would stay without metadata and
			// without files to download. A site that gave no answer does not
			// refuse anything, since an offline one still registers models
			// whose files are copied in by hand.
			if notice != nil && meta != nil && meta.Answer.Definite() && !req.Force {
				writeProductError(w, http.StatusUnprocessableEntity, notice.Code, notice.Message, notice.Params)
				return
			}
			a.applyFetchedMetadata(r.Context(), entity, meta)
			// A registration without a chosen ref would otherwise follow a moving
			// default branch: every node could download different bytes under the
			// same identity. Pin the commit the branch points at now when the
			// upstream told us; an unreachable repository stays unpinned and the
			// registration still succeeds.
			if req.Revision == "" && meta != nil && strings.TrimSpace(meta.ResolvedRevision) != "" {
				entity.Revision = strings.TrimSpace(meta.ResolvedRevision)
			}
		}
	}
	initRegisteredModelContract(entity)
	m, err := a.d.Store.UpsertModel(entity)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := a.modelDTO(m, true)
	out.MetadataNotice = notice
	writeJSON(w, http.StatusCreated, out)
}

func (a *apiHandlers) deleteModel(w http.ResponseWriter, r *http.Request) {
	id := parseUint(chi.URLParam(r, "id"))
	if id == 0 {
		writeProductError(w, http.StatusBadRequest, ErrorModelIDInvalid, "invalid model id", nil)
		return
	}
	if _, err := a.modelForRequest(r.Context(), id); err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	ids, err := relatedDeletionIDs(r)
	if err != nil {
		writeRelatedDeletionInputError(w)
		return
	}
	var removalErr error
	if len(ids) == 0 {
		removalErr = a.deployments().DeleteModelRegistration(r.Context(), id)
	} else {
		removalErr = a.d.Store.DeleteModelWithStoppedDeployments(id, ids)
	}
	if err := removalErr; err != nil {
		if len(ids) == 0 {
			writeLifecycleErr(w, err)
			return
		}
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeErr(w, http.StatusNotFound, err)
		case errors.Is(err, store.ErrStateChanged):
			writeRelatedDeletionChanged(w)
		case errors.Is(err, store.ErrCacheDeletionPending):
			writeErr(w, http.StatusConflict, err)
		case errors.Is(err, store.ErrReferenced):
			writeProductError(w, http.StatusConflict, ErrorModelInUse, "The model is referenced by a deployment. Delete the related deployments first.", nil)
		default:
			writeErr(w, http.StatusInternalServerError, err)
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// updateModelInferenceConfig stores the model's editable operation contract
// and input modalities. Empty operations are accepted, but they mean "none
// declared": the next template deployment of the model fills them again.
func (a *apiHandlers) updateModelInferenceConfig(w http.ResponseWriter, r *http.Request) {
	if _, err := a.modelForRequest(r.Context(), parseUint(chi.URLParam(r, "id"))); err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	var req struct {
		Operations      []inferenceapi.Operation `json:"operations"`
		InputModalities []string                 `json:"input_modalities"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&req); err != nil {
		writeProductError(w, http.StatusBadRequest, ErrorModelInferenceConfigInvalid, "invalid model inference config JSON", map[string]any{"detail": err.Error()})
		return
	}
	operations, modalities, err := inferenceapi.NormalizeModelConfig(req.Operations, req.InputModalities)
	if err != nil {
		writeProductError(w, http.StatusBadRequest, ErrorModelInferenceConfigInvalid, err.Error(), map[string]any{"detail": err.Error()})
		return
	}
	if operations == nil {
		operations = []inferenceapi.Operation{}
	}
	operationsJSON, err := json.Marshal(operations)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	modalitiesJSON, err := json.Marshal(modalities)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	model, err := a.d.Store.SetModelInferenceConfig(parseUint(chi.URLParam(r, "id")), string(operationsJSON), string(modalitiesJSON))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, err)
		} else {
			writeErr(w, http.StatusInternalServerError, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, a.modelDTO(model, true))
}

func (a *apiHandlers) getModel(w http.ResponseWriter, r *http.Request) {
	id := parseUint(chi.URLParam(r, "id"))
	m, err := a.modelForRequest(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, a.modelDTO(m, true))
}

func (a *apiHandlers) syncModelToNode(w http.ResponseWriter, r *http.Request) {
	if a.d.ModelTransfers == nil {
		writeProductError(w, http.StatusServiceUnavailable, ErrorModelSyncUnavailable, "model sync is not configured", nil)
		return
	}
	id := parseUint(chi.URLParam(r, "id"))
	nodeUUID := chi.URLParam(r, "uuid")
	if a.d.Store != nil {
		if _, err := a.modelForRequest(r.Context(), id); err != nil {
			writeStoreErr(w, err)
			return
		}
		if _, err := a.nodeForRequest(r, nodeUUID, store.GrantActionUse); err != nil {
			writeStoreErr(w, err)
			return
		}
	}
	var req struct {
		SourceNode   string `json:"source_node"`
		RateLimitKiB *int   `json:"rate_limit_kib_s"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req)
	if a.d.Store != nil && strings.TrimSpace(req.SourceNode) != "" {
		if _, err := a.nodeForRequest(r, req.SourceNode, store.GrantActionUse); err != nil {
			writeStoreErr(w, err)
			return
		}
	}
	rate := -1
	if req.RateLimitKiB != nil {
		rate = *req.RateLimitKiB
	}
	if req.RateLimitKiB != nil && rate < 0 {
		writeProductError(w, http.StatusBadRequest, ErrorModelSyncUnavailable, "rate_limit_kib_s must be non-negative", nil)
		return
	}
	var (
		mf  *store.ModelFile
		err error
	)
	mf, err = a.d.ModelTransfers.SyncForTenant(r.Context(), requestTenantID(r.Context()), id, nodeUUID, req.SourceNode, rate)
	if err != nil {
		writeErr(w, http.StatusConflict, deployment.ModelFilePathProductError(err))
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"state": mf.State, "transfer_id": mf.TransferID, "message": mf.Message})
}

func (a *apiHandlers) probeModelToNode(w http.ResponseWriter, r *http.Request) {
	if a.d.ModelTransfers == nil {
		writeProductError(w, http.StatusServiceUnavailable, ErrorModelSyncUnavailable, "model direct probe is not configured", nil)
		return
	}
	var req struct {
		SourceNode string `json:"source_node"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req)
	if strings.TrimSpace(req.SourceNode) == "" {
		writeProductError(w, http.StatusBadRequest, ErrorModelSyncUnavailable, "source_node is required for direct model probe", nil)
		return
	}
	if a.d.Store != nil {
		if _, err := a.modelForRequest(r.Context(), parseUint(chi.URLParam(r, "id"))); err != nil {
			writeStoreErr(w, err)
			return
		}
		if _, err := a.nodeForRequest(r, chi.URLParam(r, "uuid"), store.GrantActionUse); err != nil {
			writeStoreErr(w, err)
			return
		}
		if _, err := a.nodeForRequest(r, req.SourceNode, store.GrantActionUse); err != nil {
			writeStoreErr(w, err)
			return
		}
	}
	var probeErr error
	probeErr = a.d.ModelTransfers.ProbeForTenant(r.Context(), requestTenantID(r.Context()), parseUint(chi.URLParam(r, "id")), chi.URLParam(r, "uuid"), req.SourceNode)
	if probeErr != nil {
		writeErr(w, http.StatusConflict, probeErr)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"state": "ready"})
}

func (a *apiHandlers) cancelModelSync(w http.ResponseWriter, r *http.Request) {
	if a.d.ModelTransfers == nil {
		writeProductError(w, http.StatusServiceUnavailable, ErrorModelSyncUnavailable, "model sync is not configured", nil)
		return
	}
	id := parseUint(chi.URLParam(r, "id"))
	nodeUUID := chi.URLParam(r, "uuid")
	if a.d.Store != nil {
		if _, err := a.modelForRequest(r.Context(), id); err != nil {
			writeStoreErr(w, err)
			return
		}
		if _, err := a.nodeForRequest(r, nodeUUID, store.GrantActionUse); err != nil {
			writeStoreErr(w, err)
			return
		}
	}
	var (
		mf  *store.ModelFile
		err error
	)
	mf, err = a.d.ModelTransfers.CancelForTenant(r.Context(), requestTenantID(r.Context()), id, nodeUUID)
	if err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"state": mf.State, "transfer_id": mf.TransferID, "message": mf.Message,
	})
}

func writeModelFileReferenced(w http.ResponseWriter, err error) {
	params := map[string]any{}
	var referenced *store.ModelFileReferencedError
	if errors.As(err, &referenced) {
		params["deployment_ids"] = referenced.DeploymentIDs
	}
	writeProductError(w, http.StatusConflict, ErrorModelInUse, err.Error(), params)
}

func (a *apiHandlers) nodeFSList(w http.ResponseWriter, r *http.Request) {
	if a.d.CallNode == nil {
		writeProductError(w, http.StatusServiceUnavailable, ErrorNodeRPCUnavailable, "node RPC is not configured", nil)
		return
	}
	uuid := chi.URLParam(r, "uuid")
	path := strings.TrimSpace(r.URL.Query().Get("path"))
	if path == "" {
		path = "/"
	}
	out, err := callNodeFSList(r.Context(), a.d.CallNode, uuid, path)
	if err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	items := out.Entries
	if items == nil {
		items = []fsEntry{}
	}
	writeJSON(w, http.StatusOK, fsListing{Path: out.Path, Items: items, Total: len(items)})
}

func relatedDeletionLimit() int { return store.RelatedDeletionLimit }

func relatedDeletionDTO(rows []store.RelatedDeploymentDeletion, without bool, requireAll bool) dto.RelatedDeletionPreview {
	out := dto.RelatedDeletionPreview{RelatedDeployments: make([]dto.RelatedDeploymentDeletion, 0, len(rows)), EligibleIDs: []uint{}, Limit: store.RelatedDeletionLimit, CanDelete: without}
	for _, row := range rows {
		item := dto.RelatedDeploymentDeletion{ID: row.ID, Name: row.Name, State: string(row.State), InstanceCount: row.InstanceCount, CanDelete: row.CanDelete}
		if row.CanDelete {
			out.EligibleIDs = append(out.EligibleIDs, row.ID)
		} else if row.State != store.DeployStopped {
			item.ReasonCode = messages.ErrorRelatedDeploymentNotStopped
		} else {
			item.ReasonCode = messages.ErrorRelatedDeploymentHasInstances
		}
		out.RelatedDeployments = append(out.RelatedDeployments, item)
	}
	out.CanDeleteWithRelated = len(out.EligibleIDs) > 0 && len(out.EligibleIDs) <= out.Limit
	if requireAll {
		out.CanDeleteWithRelated = out.CanDeleteWithRelated && len(out.EligibleIDs) == len(rows)
	} else {
		out.CanDeleteWithRelated = out.CanDeleteWithRelated && without
	}
	return out
}
func (a *apiHandlers) modelDeletionPreview(w http.ResponseWriter, r *http.Request) {
	id := parseUint(chi.URLParam(r, "id"))
	if id == 0 {
		writeProductError(w, http.StatusBadRequest, ErrorModelIDInvalid, "invalid model id", nil)
		return
	}
	rows, err := a.d.Store.ModelDeletionPlanForTenant(id, requestTenantID(r.Context()))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, relatedDeletionDTO(rows, len(rows) == 0, true))
}

func requestTenantID(ctx context.Context) uint {
	principal, ok := auth.PrincipalFromContext(ctx)
	if !ok {
		return 0
	}
	return principal.TenantID
}

func (a *apiHandlers) nodeForTenantID(uuid string, tenantID uint, action string) (*store.Node, error) {
	return a.d.Store.NodeWithGPUsForTenant(uuid, tenantID, action)
}

func (a *apiHandlers) nodeForContext(ctx context.Context, uuid, action string) (*store.Node, error) {
	return a.nodeForTenantID(uuid, requestTenantID(ctx), action)
}

// nodeForTenantIDByID is the ID-shaped counterpart used by read models that
// already carry a node foreign key. The initial ID lookup only resolves the
// UUID; the tenant-scoped lookup remains the authorization boundary.
func (a *apiHandlers) nodeForTenantIDByID(id, tenantID uint) (*store.Node, error) {
	if tenantID == 0 {
		return nil, store.ErrTenantContextRequired
	}
	if id == 0 {
		return nil, store.ErrNotFound
	}
	node, err := a.d.Store.NodeByID(id)
	if err != nil {
		return nil, err
	}
	return a.d.Store.NodeWithGPUsForTenant(node.UUID, tenantID, store.GrantActionRead)
}

func (a *apiHandlers) modelForRequest(ctx context.Context, id uint) (*store.Model, error) {
	return a.d.Store.GetModelForTenant(id, requestTenantID(ctx))
}

func (a *apiHandlers) deploymentForRequest(ctx context.Context, id uint) (*store.Deployment, error) {
	return a.d.Store.GetDeploymentForTenant(id, requestTenantID(ctx))
}

// deploymentVisibleForRequest also recognizes a deleted deployment's
// tenant-owned tombstone. Historical scheduling and sharing views retain
// those rows by name, while live-resource handlers continue to use
// deploymentForRequest and therefore return not found.
func (a *apiHandlers) deploymentVisibleForRequest(ctx context.Context, id uint) bool {
	tenantID := requestTenantID(ctx)
	names, err := a.d.Store.DeploymentNamesForTenant([]uint{id}, tenantID)
	if err != nil {
		return false
	}
	_, ok := names[id]
	return ok
}

func (a *apiHandlers) instanceForRequest(ctx context.Context, uuid string) (*store.Instance, error) {
	return a.d.Store.InstanceByUUIDForTenant(uuid, requestTenantID(ctx))
}

func (a *apiHandlers) modelsForRequest(ctx context.Context, sourceIDs ...string) ([]store.Model, error) {
	return a.d.Store.ListModelsForTenant(requestTenantID(ctx), sourceIDs...)
}

func (a *apiHandlers) modelFileAtForRequest(ctx context.Context, ref store.FileRef) (*store.ModelFile, error) {
	return a.d.Store.ModelFileAtForTenant(ref, requestTenantID(ctx))
}
