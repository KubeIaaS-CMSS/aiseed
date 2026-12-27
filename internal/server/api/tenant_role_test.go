package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"aiseed.ai/aiseed/internal/server/auth"
)

func TestTenantRoleMiddlewareRequiresTheActiveTenantRole(t *testing.T) {
	h := (&apiHandlers{}).tenantRole(auth.TenantRoleOperator)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	tests := []struct {
		name       string
		principal  auth.Principal
		statusCode int
	}{
		{name: "operator", principal: auth.Principal{TenantID: 1, TenantRole: auth.TenantRoleOperator}, statusCode: http.StatusNoContent},
		{name: "admin", principal: auth.Principal{TenantID: 1, TenantRole: auth.TenantRoleAdmin}, statusCode: http.StatusNoContent},
		{name: "viewer", principal: auth.Principal{TenantID: 1, TenantRole: auth.TenantRoleViewer}, statusCode: http.StatusForbidden},
		{name: "platform admin without membership role", principal: auth.Principal{TenantID: 1, Role: "admin"}, statusCode: http.StatusForbidden},
		{name: "missing tenant", principal: auth.Principal{TenantRole: auth.TenantRoleOperator}, statusCode: http.StatusConflict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/deployments", nil)
			req = req.WithContext(auth.WithPrincipal(req.Context(), tt.principal))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tt.statusCode {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tt.statusCode, rec.Body.String())
			}
		})
	}
}
