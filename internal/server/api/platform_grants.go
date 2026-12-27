package api

import (
	"net/http"
	"strings"

	"aiseed.ai/aiseed/internal/server/store"
)

type platformTenantGrantRequest struct {
	ResourceType string   `json:"resource_type"`
	ResourceID   *uint    `json:"resource_id,omitempty"`
	ResourceUUID *string  `json:"resource_uuid,omitempty"`
	Actions      []string `json:"actions"`
}

func (a *apiHandlers) putPlatformTenantGrant(w http.ResponseWriter, r *http.Request) {
	ctx, ok := a.requirePlatformAuditContext(w, r, 0)
	if !ok {
		return
	}
	if ctx.TargetTenantID == 0 {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "target tenant is required", map[string]any{"field": "tenant_id"})
		return
	}
	p, _ := requestPrincipal(r)
	var req platformTenantGrantRequest
	if !decodeStrictJSONBody(w, r, &req) {
		return
	}
	resourceType := strings.TrimSpace(req.ResourceType)
	var resourceID uint
	if req.ResourceID != nil {
		resourceID = *req.ResourceID
	}
	if req.ResourceUUID != nil {
		uuid := strings.TrimSpace(*req.ResourceUUID)
		if resourceType != store.ResourceTypeNode || req.ResourceID != nil || uuid == "" {
			writeFieldInvalid(w, "resource_uuid", "use a node UUID in place of resource_id")
			return
		}
		node, err := a.d.Store.NodeByUUID(uuid)
		if err != nil {
			a.writeTenantManagementError(w, err)
			return
		}
		resourceID = node.ID
	}
	if resourceID == 0 {
		writeFieldInvalid(w, "resource_id", "identify the resource to grant")
		return
	}
	grant, err := a.d.Store.GrantPlatformTenantResource(ctx.TargetTenantID, resourceID, resourceType, req.Actions, store.AuditEvent{
		ActorTenantID: p.TenantID, ActorUserID: p.UserID, PrincipalKind: p.CredentialKind, Reason: ctx.Reason, CorrelationID: ctx.CorrelationID,
	})
	if err != nil {
		a.writeTenantManagementError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tenantGrantDTOFromStore(*grant))
}
