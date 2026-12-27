package api

import (
	"net/http"
	"strconv"

	"aiseed.ai/aiseed/internal/server/store"
)

// operatorEvent records an operator's order on the deployment's timeline, with
// the user who gave it as params["actor"] when the request names one. The
// platform's own actions (the controller, the automation) are recorded without
// an actor: nobody ordered them.
func (a *apiHandlers) operatorEvent(r *http.Request, deploymentID uint, code string, params map[string]any) {
	if params == nil {
		params = map[string]any{}
	}
	if claims, ok := a.claimsFromRequest(r); ok && claims.Username != "" {
		params["actor"] = claims.Username
	}
	a.d.Store.AddDeploymentEventCode(deploymentID, operatorEventKind(code), code, params)
}

// operatorEventKind is the kind the scheduling history's catalogue writes an
// order with (store.SchedulingEventKind): the orders recorded only for the
// history (a replica count, sleep, wake) stay out of EventKindSchedule, whose
// newest entry is what a deployment's placement status reports, while the
// restarts and retries that were recorded there before stay there. A code the
// catalogue does not list is a schedule entry.
func operatorEventKind(code string) string {
	if kind, ok := store.SchedulingEventKind(code); ok {
		return kind
	}
	return store.EventKindSchedule
}

// sleepOrdered records an operator's sleep order. scope says what the order
// named: the whole deployment, one PD role or one replica; instances are the
// ones the order was stamped on when it named them; wakeOnRequest whether a
// request wakes them (false: the sleep is held).
func (a *apiHandlers) sleepOrdered(r *http.Request, deploymentID uint, level int, mode, scope, role string, instances []string, wakeOnRequest bool) {
	params := map[string]any{"level": level, "mode": mode, "scope": scope, "wake_on_request": wakeOnRequest}
	if role != "" {
		params["role"] = role
	}
	if len(instances) > 0 {
		params["instances"] = instances
	}
	a.operatorEvent(r, deploymentID, store.EventSleepOrdered, params)
}

// wakeOrdered records the instances an operator's wake order started waking;
// an order that woke none (all of them wait for room) leaves no entry here,
// since the wait has its own.
func (a *apiHandlers) wakeOrdered(r *http.Request, deploymentID uint, instances []string) {
	if len(instances) > 0 {
		a.operatorEvent(r, deploymentID, store.EventWakeOrdered, map[string]any{"instances": instances})
	}
}

type auditEventDTO struct {
	ID             uint   `json:"id"`
	TenantID       uint   `json:"tenant_id"`
	ActorTenantID  uint   `json:"actor_tenant_id,omitempty"`
	TargetTenantID *uint  `json:"target_tenant_id,omitempty"`
	ActorUserID    uint   `json:"actor_user_id,omitempty"`
	PrincipalKind  string `json:"principal_kind,omitempty"`
	Action         string `json:"action"`
	ResourceType   string `json:"resource_type,omitempty"`
	ResourceID     string `json:"resource_id,omitempty"`
	ResultCode     string `json:"result_code"`
	CorrelationID  string `json:"correlation_id,omitempty"`
	Reason         string `json:"reason,omitempty"`
	Details        string `json:"details,omitempty"`
	PreviousHash   string `json:"previous_hash,omitempty"`
	IntegrityHash  string `json:"integrity_hash,omitempty"`
	CreatedAt      string `json:"created_at"`
}

func auditEventDTOFromStore(row store.AuditEvent) auditEventDTO {
	return auditEventDTO{
		ID: row.ID, TenantID: row.TenantID, ActorTenantID: row.ActorTenantID,
		TargetTenantID: row.TargetTenantID, ActorUserID: row.ActorUserID,
		PrincipalKind: row.PrincipalKind, Action: row.Action, ResourceType: row.ResourceType,
		ResourceID: row.ResourceID, ResultCode: row.ResultCode, CorrelationID: row.CorrelationID,
		Reason: row.Reason, Details: row.Details, PreviousHash: row.PreviousHash,
		IntegrityHash: row.IntegrityHash, CreatedAt: row.CreatedAt.UTC().Format("2006-01-02T15:04:05.999999999Z07:00"),
	}
}

func auditLimit(r *http.Request) int {
	limit, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil {
		return 100
	}
	return limit
}

// listTenantAudit exposes only the active tenant's append-only audit ledger.
func (a *apiHandlers) listTenantAudit(w http.ResponseWriter, r *http.Request) {
	rows, err := a.d.Store.ListAuditEventsForTenant(requestTenantID(r.Context()), auditLimit(r))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]auditEventDTO, 0, len(rows))
	for _, row := range rows {
		out = append(out, auditEventDTOFromStore(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "total": len(out)})
}

// listPlatformAudit is reserved for the explicit platform-admin surface.
func (a *apiHandlers) listPlatformAudit(w http.ResponseWriter, r *http.Request) {
	ctx, ok := a.requirePlatformAuditContext(w, r, 0)
	if !ok || ctx.TargetTenantID == 0 {
		if ok {
			writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "target_tenant_id is required", map[string]any{"field": "target_tenant_id"})
		}
		return
	}
	rows, err := a.d.Store.ListAuditEventsPlatformForTenant(ctx.TargetTenantID, auditLimit(r))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := a.appendPlatformAudit(r, ctx, "platform.audit.read", "audit", strconv.FormatUint(uint64(ctx.TargetTenantID), 10), "OK", map[string]any{"limit": auditLimit(r)}); err != nil {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	out := make([]auditEventDTO, 0, len(rows))
	for _, row := range rows {
		out = append(out, auditEventDTOFromStore(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "total": len(out)})
}
