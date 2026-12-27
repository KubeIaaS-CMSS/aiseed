package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/store"
)

// withPlatformResourceGrant makes the explicit allocation step visible in
// lifecycle fixtures. Creation itself never implies tenant authorization.
func withPlatformResourceGrant(t *testing.T, st *store.Store, kind string, res *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	if res.Code != http.StatusCreated {
		return res
	}
	var created struct {
		ID uint `json:"id"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &created); err != nil || created.ID == 0 {
		t.Fatalf("created resource=%s err=%v", res.Body, err)
	}
	tenant, err := st.DefaultTenant()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.GrantTenantResource(tenant.ID, created.ID, 0, kind, []string{store.GrantActionRead, store.GrantActionUse, store.GrantActionManage}, time.Time{}, nil); err != nil {
		t.Fatal(err)
	}
	return res
}
