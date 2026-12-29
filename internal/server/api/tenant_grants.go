package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

func (a *apiHandlers) listTenantGrants(w http.ResponseWriter, r *http.Request) {
	p, ok := requestPrincipal(r)
	if !ok || p.TenantID == 0 {
		writeProductError(w, http.StatusConflict, ErrorTenantContextRequired, "select a tenant before using this resource", nil)
		return
	}
	rows, err := a.d.Store.ListTenantResourceGrants(p.TenantID, r.URL.Query().Get("resource_type"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	items := make([]tenantGrantDTO, 0, len(rows))
	for _, row := range rows {
		items = append(items, tenantGrantDTOFromStore(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (a *apiHandlers) putTenantGrant(w http.ResponseWriter, r *http.Request) {
	p, ok := requestPrincipal(r)
	if !ok || p.TenantID == 0 {
		writeProductError(w, http.StatusConflict, ErrorTenantContextRequired, "select a tenant before using this resource", nil)
		return
	}
	var req tenantGrantRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	grant, err := a.d.Store.NarrowTenantResourceGrantAs(p, req.ResourceID, strings.TrimSpace(req.ResourceType), req.Actions, middleware.GetReqID(r.Context()))
	if err != nil {
		a.writeTenantManagementError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tenantGrantDTOFromStore(*grant))
}

func (a *apiHandlers) previewTenantGrantRevocation(w http.ResponseWriter, r *http.Request) {
	p, ok := requestPrincipal(r)
	if !ok || p.TenantID == 0 {
		writeProductError(w, http.StatusConflict, ErrorTenantContextRequired, "select a tenant before using this resource", nil)
		return
	}
	id, err := strconv.ParseUint(chi.URLParam(r, "resource_id"), 10, 32)
	if err != nil || id == 0 {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "resource_id must be positive", map[string]any{"field": "resource_id"})
		return
	}
	impact, err := a.d.Store.PreviewTenantGrantRevocation(p, strings.TrimSpace(r.URL.Query().Get("resource_type")), uint(id))
	if err != nil {
		a.writeTenantManagementError(w, err)
		return
	}
	type affectedDeployment struct {
		ID   uint   `json:"id"`
		Name string `json:"name"`
	}
	items := make([]affectedDeployment, 0, len(impact.Deployments))
	for _, dep := range impact.Deployments {
		items = append(items, affectedDeployment{ID: dep.ID, Name: dep.Name})
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"deployments": items, "instances": impact.Instances})
}

func (a *apiHandlers) deleteTenantGrant(w http.ResponseWriter, r *http.Request) {
	p, ok := requestPrincipal(r)
	if !ok || p.TenantID == 0 {
		writeProductError(w, http.StatusConflict, ErrorTenantContextRequired, "select a tenant before using this resource", nil)
		return
	}
	id, err := strconv.ParseUint(chi.URLParam(r, "resource_id"), 10, 32)
	if err != nil || id == 0 {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "resource_id must be positive", map[string]any{"field": "resource_id"})
		return
	}
	if err := a.d.Store.RevokeTenantResourceAs(p, uint(id), strings.TrimSpace(r.URL.Query().Get("resource_type")), middleware.GetReqID(r.Context())); err != nil {
		a.writeTenantManagementError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
