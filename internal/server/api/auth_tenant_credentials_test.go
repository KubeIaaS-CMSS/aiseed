package api

import (
	"net/http"
	"testing"
)

func TestTenantManagementBearerMustMatchSessionScope(t *testing.T) {
	_, signer, router := newSessionRouter(t)
	cookie, original := sessionLogin(t, router, "aiseed-test-password-2026")
	claims, err := signer.Verify(original)
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"missing_scope", "missing_version", "wrong_tenant", "wrong_version", "wrong_user"} {
		t.Run(state, func(t *testing.T) {
			candidate := claims
			switch state {
			case "missing_scope":
				candidate.TenantID, candidate.MembershipVersion = 0, 0
			case "missing_version":
				candidate.MembershipVersion = 0
			case "wrong_tenant":
				candidate.TenantID++
			case "wrong_version":
				candidate.MembershipVersion++
			case "wrong_user":
				candidate.UserID++
			}
			bearer, err := signer.Sign(candidate)
			if err != nil {
				t.Fatal(err)
			}
			if rec := sessionRequest(router, http.MethodGet, "/api/v1/auth/me", cookie, bearer); rec.Code != http.StatusUnauthorized {
				t.Errorf("scope mismatch accepted or fell back to cookie: status=%d body=%s", rec.Code, rec.Body)
			}
		})
	}
	if rec := sessionRequest(router, http.MethodGet, "/api/v1/auth/me", nil, original); rec.Code != http.StatusOK {
		t.Errorf("correctly scoped bearer rejected: status=%d", rec.Code)
	}
	if rec := sessionRequest(router, http.MethodGet, "/api/v1/auth/me", cookie, ""); rec.Code != http.StatusOK {
		t.Errorf("opaque session cookie rejected: status=%d", rec.Code)
	}
}
