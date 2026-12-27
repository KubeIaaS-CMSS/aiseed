package proxy

import (
	"fmt"
	"net/http"
	"testing"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
)

// playgroundTestRequest supplies the identity normally resolved by the
// management middleware to tests that exercise the downstream model protocol.
func playgroundTestRequest(t testing.TB, st *store.Store, r *http.Request) *http.Request {
	t.Helper()
	claims, ok := auth.ClaimsFrom(r.Context())
	if !ok {
		claims = auth.Claims{Role: "admin", TenantRole: auth.TenantRoleAdmin}
	}
	if claims.UserID == 0 {
		claims.UserID = 1
	}
	if claims.TenantID == 0 {
		claims.TenantID = proxyTestTenant(t, st)
	}
	return r.WithContext(auth.WithClaims(r.Context(), claims))
}

func proxyTestTenant(t testing.TB, st *store.Store) uint {
	t.Helper()
	var tenant store.Tenant
	if err := st.DB().Where("slug = ?", "default").First(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	return tenant.ID
}

func proxyEnsureUserMembership(t testing.TB, st *store.Store, userID uint) {
	t.Helper()
	var user store.User
	if err := st.DB().Where("id = ?", userID).First(&user).Error; err != nil {
		user = store.User{ID: userID, Username: fmt.Sprintf("proxy-fixture-%d", userID), Role: "user"}
		if err := st.DB().Create(&user).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := st.EnsureDefaultMembership(&user); err != nil {
		t.Fatal(err)
	}
}

func proxyTenantize(t testing.TB, st *store.Store, dep *store.Deployment) *store.Deployment {
	t.Helper()
	if dep.TenantID == 0 {
		dep.TenantID = proxyTestTenant(t, st)
	}
	return dep
}

func playgroundTestHandler(t testing.TB, st *store.Store, next http.HandlerFunc) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		next(w, playgroundTestRequest(t, st, r))
	}
}
