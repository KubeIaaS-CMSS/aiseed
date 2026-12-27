package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestTenantManagementDescriptorUsesActualMembershipRole(t *testing.T) {
	rig := newTenantRouteRoleRig(t)
	for _, role := range []string{auth.TenantRoleViewer, auth.TenantRoleOperator, auth.TenantRoleAdmin} {
		t.Run(role, func(t *testing.T) {
			claims, err := rig.signer.Verify(rig.token(t, role))
			if err != nil {
				t.Fatal(err)
			}
			var user store.User
			if err := rig.st.DB().First(&user, claims.UserID).Error; err != nil {
				t.Fatal(err)
			}
			session, _, err := rig.st.CreateManagementSession(&user, time.Hour, time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			token, _, err := rig.st.CreatePlatformTokenForTenant(user.ID, claims.TenantID, "descriptor", store.PlatformTokenRead, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, kind := range []string{"session", "platform_token"} {
				t.Run(kind, func(t *testing.T) {
					interactive := kind == "session"
					req := httptest.NewRequest(http.MethodGet, "/api/v1/tenant/management", nil)
					if interactive {
						req.AddCookie(&http.Cookie{Name: managementCookie, Value: session})
					} else {
						req.Header.Set("Authorization", "Bearer "+token)
					}
					rec := httptest.NewRecorder()
					rig.h.ServeHTTP(rec, req)
					var got map[string]any
					if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
						t.Fatalf("descriptor=%d %s err=%v", rec.Code, rec.Body, err)
					}
					admin := role == auth.TenantRoleAdmin
					want := map[string]any{"tenant_id": float64(1), "members": admin, "create_local_accounts": admin && interactive,
						"manage_invitations": admin && interactive, "accept_invitations": interactive, "quotas": admin, "grants": admin, "audit": true, "platform": false,
						"roles": []any{"tenant_viewer", "tenant_operator", "tenant_admin"}, "member_statuses": []any{"active", "suspended", "locked"}, "platform_statuses": []any{"active", "suspended"}}
					if !reflect.DeepEqual(got, want) {
						t.Fatalf("descriptor=%+v want=%+v", got, want)
					}
					if rec.Header().Get("Cache-Control") != "no-store" {
						t.Fatal("permissions may be cached across tenant switch")
					}
				})
			}
		})
	}
	if got := rig.do(t, "", http.MethodGet, "/api/v1/tenant/management", ""); got != http.StatusUnauthorized {
		t.Fatalf("anonymous descriptor=%d", got)
	}
	if got := rig.do(t, rig.token(t, auth.TenantRoleViewer), http.MethodPost, "/api/v1/tenant/management", "{}"); got != http.StatusMethodNotAllowed {
		t.Fatalf("unsupported descriptor method=%d", got)
	}
}
