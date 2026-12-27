package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"aiseed.ai/aiseed/internal/server/aihelper"
	"aiseed.ai/aiseed/internal/server/api/dto"

	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/inferenceapi"
	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/internal/server/planning"
	"aiseed.ai/aiseed/internal/server/store"
)

func (a *apiHandlers) aiAvailable(w http.ResponseWriter, r *http.Request) {
	tenantID := requestTenantID(r.Context())
	out := dto.AIAvailability{PermissionModes: []string{string(aihelper.ChangeReadOnly), string(aihelper.ChangeConfirm), string(aihelper.ChangeAutoReversible), string(aihelper.ChangeAutoAll)}, DefaultPermissionMode: string(aihelper.ChangeConfirm)}
	query := r.URL.Query()
	for _, field := range []string{"model", "tenant_id", "platform_model"} {
		if query.Has(field) {
			writeFieldInvalid(w, field, "use a saved AI configuration")
			return
		}
	}
	id, err := strconv.ParseUint(query.Get("config_id"), 10, strconv.IntSize)
	if query.Has("config_id") && (len(query["config_id"]) != 1 || err != nil || id == 0) {
		writeFieldInvalid(w, "config_id", "must be a single positive integer")
		return
	}
	var cfg *store.AIConfig
	if id != 0 {
		cfg, err = a.d.Store.AIConfigByIDForTenant(uint(id), tenantID)
		if err != nil {
			writeStoreErr(w, err)
			return
		}
	} else {
		cfg, err = a.d.Store.DefaultAIConfigForTenant(tenantID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			writeStoreErr(w, err)
			return
		}
	}
	if cfg != nil && a.d.AI != nil {
		out.Available = true
		out.Source = cfg.Source
		if out.Source == "" {
			out.Source = store.AIConfigSourceExternal
		}
		out.BackendName = cfg.Model
		imageInput := cfg.ImageInput
		if out.Source == store.AIConfigSourceInferenceService {
			out.Available, imageInput = false, false
			if cfg.DeploymentID != nil {
				dep, depErr := a.d.Store.GetDeploymentForTenant(*cfg.DeploymentID, tenantID)
				if depErr != nil && !errors.Is(depErr, store.ErrNotFound) {
					writeStoreErr(w, depErr)
					return
				}
				if depErr == nil {
					backend, ok, err := planning.ResolveAssistantBackend(a.d.Store, dep, tenantID)
					if err != nil {
						writeStoreErr(w, err)
						return
					}
					out.BackendName = dep.Name
					out.Available, imageInput = ok, backend.ImageInput()
				}
			}
		}
		if out.Available && imageInput {
			out.ImageInput = true
			out.Images = &dto.AIImageLimit{PerMessage: aihelper.ImagesPerMessage, PerRequest: aihelper.ImagesPerRequest,
				MaxBytes: aihelper.ImageMaxBytes, MaxSide: aihelper.ImageMaxSide}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// aiAskMaxBytes bounds an ask's body: every image the request may carry,
// base64-encoded, and the text around them.
const aiAskMaxBytes = aihelper.ImagesPerRequest*aihelper.ImageMaxBytes*4/3 + 1<<20

func (a *apiHandlers) listAIConfigs(w http.ResponseWriter, r *http.Request) {
	cs, err := a.d.Store.ListAIConfigsForTenant(requestTenantID(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	// Never return the API key: dto.AIConfigView has no field for it.
	out := make([]dto.AIConfigView, 0, len(cs))
	for i := range cs {
		out = append(out, a.aiConfigView(r.Context(), &cs[i]))
	}
	writeJSON(w, http.StatusOK, dto.NewList(out))
}

func (a *apiHandlers) createAIConfig(w http.ResponseWriter, r *http.Request) {
	var req dto.AIConfigRequest
	if !decodeStrictJSONBody(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeFieldInvalid(w, "name", "is required")
		return
	}
	if !validateAIConfigName(w, name, "") {
		return
	}
	source, ok := normalizeAIConfigSource(w, req.Source)
	if !ok {
		return
	}
	// Fill base_url/model from a preset if given and not overridden, then
	// store the base address the way an edit does. An address may be left
	// empty here: a preset fills it, and a service stored without one is a
	// configuration the assistant reports as unusable, not a lost write.
	imageInput := false
	if p, ok := aihelper.Presets[req.Preset]; ok {
		if req.BaseURL == "" {
			req.BaseURL = p.BaseURL
		}
		if req.Model == "" {
			req.Model = p.Model
			imageInput = p.ImageInput
		}
	}
	if req.ImageInput != nil {
		imageInput = *req.ImageInput
	}
	if !validateAIConfigSourceFields(w, &source, req.DeploymentID, &req.Preset, &req.BaseURL, &req.APIKey, &req.Model, &req.ProxyMode, &req.ProxyURL, req.ImageInput) {
		return
	}
	if source == store.AIConfigSourceInferenceService {
		if !a.validateAIInferenceDeployment(w, requestTenantID(r.Context()), *req.DeploymentID) {
			return
		}
	}
	if source == store.AIConfigSourceExternal {
		if strings.TrimSpace(req.BaseURL) == "" {
			writeFieldInvalid(w, "base_url", "is required for external")
			return
		}
		if strings.TrimSpace(req.Model) == "" {
			writeFieldInvalid(w, "model", "is required for external")
			return
		}
	}
	proxy, ok := validateAIProxy(w, req.ProxyMode, req.ProxyURL, false)
	if !ok {
		return
	}
	if source == store.AIConfigSourceInferenceService {
		// Internal sources have no external proxy or image configuration. Keep
		// those columns empty so a later source switch cannot resurrect them.
		proxy = aiProxyChoice{}
	}
	base, ok := validateAIBaseURL(w, req.BaseURL, false)
	if !ok {
		return
	}
	req.BaseURL = base
	if !validateAIColumn(w, "preset", req.Preset, 32) || !validateAIColumn(w, "model", req.Model, 64) {
		return
	}
	encryptedKey, err := store.EncryptAIKey(a.d.AISecretbox, req.APIKey)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	sealedProxy := ""
	if proxy.url != "" {
		if sealedProxy, ok = a.sealAIProxyURL(w, proxy.url); !ok {
			return
		}
	}
	c, err := a.d.Store.CreateAIConfigForTenant(requestTenantID(r.Context()), &store.AIConfig{
		Name: name, Preset: req.Preset, Source: source, DeploymentID: req.DeploymentID, BaseURL: req.BaseURL, APIKey: encryptedKey,
		Model: req.Model, IsDefault: req.IsDefault,
		ProxyMode: proxy.mode, ProxyURL: sealedProxy, ImageInput: imageInput,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": c.ID})
}

// deleteAIConfig removes one AI service (DELETE /api/v1/ai/configs/{id}).
// Removing the service the assistant uses hands the mark to another one in the
// same transaction, and the answer names it: the console says which service the
// assistant moved to, instead of the egress notice silently changing host.
func (a *apiHandlers) deleteAIConfig(w http.ResponseWriter, r *http.Request) {
	promoted, err := a.d.Store.DeleteAIConfigForTenant(parseUint(chi.URLParam(r, "id")), requestTenantID(r.Context()))
	if err != nil {
		writeAIStoreErr(w, err)
		return
	}
	answer := map[string]any{"status": "deleted"}
	if promoted != 0 {
		answer["promoted_id"] = promoted
	}
	writeJSON(w, http.StatusOK, answer)
}

// aiAsk runs a task (dto.AIAskRequest). Each task names its subject by
// reference and the server seeds the answer with that subject's context.
func (a *apiHandlers) aiAsk(w http.ResponseWriter, r *http.Request) {
	principal, ok := requestPrincipal(r)
	if !ok || principal.UserID == 0 || principal.TenantID == 0 {
		writeProductError(w, http.StatusUnauthorized, ErrorAuthenticationRequired, "authentication required", nil)
		return
	}
	if a.d.AI == nil {
		writeProductError(w, http.StatusServiceUnavailable, ErrorAIEndpointNotConfigured, "no AI endpoint configured", nil)
		return
	}
	var body dto.AIAskRequest
	if !decodeBoundedJSON(w, r, &body, true, aiAskMaxBytes) {
		return
	}
	if !aihelper.ValidChangeMode(aihelper.ChangeMode(body.PermissionMode)) {
		writeProductError(w, http.StatusBadRequest, messages.ErrorAIChangeModeInvalid, "unknown assistant permission mode", nil)
		return
	}
	if !a.d.AI.AvailableForTenant(principal.TenantID) {
		writeProductError(w, http.StatusServiceUnavailable, ErrorAIEndpointNotConfigured, "no AI endpoint configured", nil)
		return
	}
	req := aihelper.AskRequest{
		Task: body.Task, Question: strings.TrimSpace(body.Question), Locale: body.Locale,
		TenantID: principal.TenantID, UserID: principal.UserID, ConfigID: body.ConfigID,
		Target: aihelper.Target{InstanceUUID: strings.TrimSpace(body.InstanceUUID), ModelID: body.ModelID, DeploymentID: body.DeploymentID, NodeUUID: strings.TrimSpace(body.NodeUUID)},
		// The tools read the platform API as this user, with their permissions.
		API: a.changeReaderFor(r, aihelper.ChangeMode(body.PermissionMode)),
	}
	for _, m := range body.History {
		req.History = append(req.History, aihelper.Message{Role: m.Role, Content: m.Content, Images: m.Images})
	}
	req.Images = body.Images
	if !validateAskImages(w, body) {
		return
	}
	if !aihelper.KnownTask(req.Task) {
		writeProductError(w, http.StatusBadRequest, ErrorAITaskInvalid, "unknown assistant task", map[string]any{"task": req.Task})
		return
	}
	if !req.TaskSubjectSet() {
		writeProductError(w, http.StatusBadRequest, ErrorAITargetRequired, "task "+req.Task+" needs its subject", map[string]any{"task": req.Task})
		return
	}
	if subjects(req.Target) > 1 {
		writeProductError(w, http.StatusBadRequest, ErrorAITargetRequired, "name at most one subject", map[string]any{"task": req.Task})
		return
	}
	asker := tenantUserInFlightKey(principal.TenantID, principal.UserID)
	if !a.aiAsks.acquire(asker) {
		writeProductError(w, http.StatusTooManyRequests, ErrorAIAskBusy, "too many questions in flight", map[string]any{"limit": aiAsksPerUser})
		return
	}
	defer a.aiAsks.release(asker)
	if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		a.aiAskStream(w, r, req)
		return
	}
	ctx, stop, allowed := a.watchManagementCall(r.Context(), r, nil)
	defer stop()
	if ctx.Err() != nil {
		writeProductError(w, http.StatusUnauthorized, ErrorAuthenticationRequired, "authentication required", nil)
		return
	}
	res, err := a.d.AI.Ask(ctx, req)
	if !allowed() {
		writeProductError(w, http.StatusUnauthorized, ErrorAuthenticationRequired, "authentication required", nil)
		return
	}
	if !writeAskErr(w, err, req) {
		return
	}
	out := dto.AIAnswer{Changes: changeCards(req.API), Answer: res.Answer, Steps: make([]dto.AIStep, 0, len(res.Steps)), Calls: res.Calls,
		Usage: dto.AIUsage{PromptTokens: res.Usage.PromptTokens, CompletionTokens: res.Usage.CompletionTokens}}
	for _, s := range res.Steps {
		out.Steps = append(out.Steps, dto.AIStep{Tool: s.Tool, Args: s.Args, MS: s.MS, Error: s.Error})
	}
	writeJSON(w, http.StatusOK, out)
}

// aiStreamPing is how often an idle answer stream says it is alive: under the
// common 60s proxy idle timeout, while a model thinks or a tool runs.
var aiStreamPing = 10 * time.Second

// aiAskStream serves /ai/ask as SSE. What fails before the model is asked
// still answers with a status code; after that every outcome is an event.
func (a *apiHandlers) aiAskStream(w http.ResponseWriter, r *http.Request, req aihelper.AskRequest) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, errStreamingUnsupported)
		return
	}
	var changes <-chan bus.Event
	if a.d.Bus != nil {
		sub := a.d.Bus.Subscribe(8, "management-session")
		defer sub.Close()
		changes = sub.C()
	}
	if !a.managementStreamAllowed(r, false) {
		writeProductError(w, http.StatusUnauthorized, ErrorAuthenticationRequired, "authentication required", nil)
		return
	}
	streamCtx, cancel := context.WithCancel(r.Context())
	defer cancel()
	events, err := a.d.AI.AskStream(streamCtx, req)
	if !writeAskErr(w, err, req) {
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fl.Flush()
	ping := time.NewTicker(aiStreamPing)
	defer ping.Stop()
	authTicker := time.NewTicker(streamAuthRecheck)
	defer authTicker.Stop()
	for {
		select {
		case <-streamCtx.Done():
			return
		case <-changes:
			if !a.managementStreamAllowed(r, false) {
				return
			}
		case <-authTicker.C:
			if !a.managementStreamAllowed(r, false) {
				return
			}
		case <-ping.C:
			_, _ = w.Write([]byte(": ping\n\n"))
			fl.Flush()
		case ev, open := <-events:
			if !open {
				return
			}
			// A queued model delta and revocation may become ready together.
			select {
			case <-changes:
				if !a.managementStreamAllowed(r, false) {
					return
				}
			default:
			}
			if ev.Kind == aihelper.EventDone || ev.Kind == aihelper.EventError || (ev.Kind == aihelper.EventStep && !ev.Running && ev.Step.Tool == "change_api") {
				if cards := changeCards(req.API); len(cards) > 0 {
					writeSSE(w, "changes", dto.AIStreamChanges{Cards: cards})
				}
			}
			writeAIEvent(w, ev, len(req.Images) > 0 || historyImages(req.History) > 0)
			fl.Flush()
		}
	}
}

// subjects counts the subjects a request names.
func subjects(t aihelper.Target) int {
	n := 0
	for _, set := range []bool{t.InstanceUUID != "", t.ModelID != 0, t.DeploymentID != 0, t.NodeUUID != ""} {
		if set {
			n++
		}
	}
	return n
}

func writeAIEvent(w http.ResponseWriter, ev aihelper.Event, withImages bool) {
	switch ev.Kind {
	case aihelper.EventStep:
		status := "running"
		if !ev.Running {
			status = "done"
			if ev.Step.Error != "" {
				status = "error"
			}
		}
		writeSSE(w, "step", dto.AIStreamStep{ID: ev.StepID, Tool: ev.Step.Tool, Args: ev.Step.Args, Status: status, MS: ev.Step.MS, Error: ev.Step.Error})
	case aihelper.EventText, aihelper.EventReasoning:
		writeSSE(w, string(ev.Kind), dto.AIStreamDelta{Delta: ev.Delta})
	case aihelper.EventDone:
		res := ev.Result
		writeSSE(w, "done", dto.AIStreamDone{Calls: res.Calls, Usage: dto.AIUsage{PromptTokens: res.Usage.PromptTokens, CompletionTokens: res.Usage.CompletionTokens},
			FirstTextMS: res.FirstTextMS, TotalMS: res.TotalMS})
	case aihelper.EventError:
		out := dto.AIStreamError{Error: ev.Err.Error()}
		switch {
		case errors.Is(ev.Err, aihelper.ErrInferenceServiceUnavailable):
			out.Code = messages.ErrorAIAssistantDeploymentUnavailable
			out.Error = aihelper.ErrInferenceServiceUnavailable.Error()
		case errors.Is(ev.Err, aihelper.ErrStreamStalled):
			out.Code = ErrorAIUpstreamStalled
		case withImages && aihelper.ImageRefused(ev.Err):
			out.Code = ErrorAIImageRejected
		}
		writeSSE(w, "error", out)
	}
}

// aiInstanceFindings runs the known-failure table over an instance's logs.
// It needs no LLM: the UI shows it first, and alone when none is configured.
func (a *apiHandlers) aiInstanceFindings(w http.ResponseWriter, r *http.Request) {
	if a.d.AI == nil {
		writeJSON(w, http.StatusOK, dto.NewList[dto.AIFinding](nil))
		return
	}
	fs, err := a.d.AI.InstanceFindings(requestTenantID(r.Context()), chi.URLParam(r, "uuid"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]dto.AIFinding, 0, len(fs))
	for _, f := range fs {
		item := dto.AIFinding{Code: f.Code, Evidence: make([]dto.AIEvidence, 0, len(f.Evidence))}
		for _, e := range f.Evidence {
			item.Evidence = append(item.Evidence, dto.AIEvidence{Line: e.Line})
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, dto.NewList(out))
}

// aiModelFit is the estimator's fit of a model on the online fleet; it needs
// no LLM either.
func (a *apiHandlers) aiModelFit(w http.ResponseWriter, r *http.Request) {
	id := parseUint(chi.URLParam(r, "id"))
	if a.d.AI == nil || id == 0 {
		writeErr(w, http.StatusNotFound, store.ErrNotFound)
		return
	}
	fit, err := a.d.AI.ModelFit(requestTenantID(r.Context()), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := dto.AIModelFit{ModelID: fit.ModelID, WeightBytes: fit.WeightBytes, Dtype: fit.Dtype, GPUMemUtil: fit.GPUMemUtil, Rows: make([]dto.AIFitRow, 0, len(fit.Rows))}
	for _, row := range fit.Rows {
		out.Rows = append(out.Rows, dto.AIFitRow(row))
	}
	writeJSON(w, http.StatusOK, out)
}

// aiAsksPerUser is how many questions one user may have in flight in a tenant: each
// runs up to a dozen model turns and tens of API reads, and a stuck tab or
// a script must not multiply that.
const aiAsksPerUser = 2

// listAIDeployments returns the server-owned choices for an inference_service
// AI configuration. The list is deliberately narrower than the general
// deployment list: a candidate must be routeable for chat right now, or be a
// sleeper the gateway is allowed to wake on request.
func (a *apiHandlers) listAIDeployments(w http.ResponseWriter, r *http.Request) {
	deps, err := a.d.Store.ListAIDeploymentSourcesForTenant(requestTenantID(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]dto.AIDeploymentCandidate, 0, len(deps))
	for i := range deps {
		candidate, ok, err := a.aiDeploymentCandidate(&deps[i], requestTenantID(r.Context()))
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if ok {
			out = append(out, candidate)
		}
	}
	writeJSON(w, http.StatusOK, dto.NewList(out))
}

// aiDeploymentCandidate applies the one availability rule shared by the
// picker and save-time validation. It intentionally uses the same instance
// sleep semantics as Playground and the public gateway.
func (a *apiHandlers) aiDeploymentCandidate(dep *store.Deployment, tenantID uint) (dto.AIDeploymentCandidate, bool, error) {
	backend, ok, err := planning.ResolveAssistantBackend(a.d.Store, dep, tenantID)
	if !ok || err != nil {
		return dto.AIDeploymentCandidate{}, false, err
	}
	return dto.AIDeploymentCandidate{
		DeploymentID:    dep.ID,
		Name:            dep.Name,
		ServedName:      dep.ServedName,
		State:           dep.State.String(),
		Sleeping:        backend.Sleeping,
		WakesOnRequest:  backend.Sleeping,
		InputModalities: backend.InputModalities,
		Operations:      []string{inferenceapi.OperationChat},
	}, true, nil
}

// validateAIInferenceDeployment is the save-time boundary for internal
// configs. It intentionally reuses the candidate filter instead of trusting
// the picker response, because a deployment may stop or lose a contract
// between listing and saving.
func (a *apiHandlers) validateAIInferenceDeployment(w http.ResponseWriter, tenantID, deploymentID uint) bool {
	if deploymentID == 0 {
		writeFieldInvalid(w, "deployment_id", "is required for inference_service")
		return false
	}
	dep, err := a.d.Store.GetDeploymentForTenant(deploymentID, tenantID)
	if err != nil {
		writeStoreErr(w, err)
		return false
	}
	if _, ok, err := a.aiDeploymentCandidate(dep, tenantID); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return false
	} else if !ok {
		writeFieldInvalid(w, "deployment_id", "must identify an available chat deployment")
		return false
	}
	return true
}
