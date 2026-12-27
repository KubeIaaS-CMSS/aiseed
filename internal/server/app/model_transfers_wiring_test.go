package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/store"
)

// The model transfer endpoints reach the controller's transfers: each answers
// what the controller says of a node it does not know, not that model sync
// is not configured, as an API left without them would.
func TestTheAPIsModelTransfersAreTheControllers(t *testing.T) {
	application, handler, token := wiredApp(t)
	tenant, err := application.Store().DefaultTenant()
	if err != nil {
		t.Fatal(err)
	}
	model, err := application.Store().UpsertModel(&store.Model{TenantID: tenant.ID, Source: "local", SourceID: "transfer-wiring", Name: "transfer-wiring"})
	if err != nil {
		t.Fatal(err)
	}
	target, _, err := application.Store().CreateNodePending("transfer-target")
	if err != nil {
		t.Fatal(err)
	}
	source, _, err := application.Store().CreateNodePending("transfer-source")
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range []*store.Node{target, source} {
		if _, err := application.Store().GrantTenantResource(tenant.ID, node.ID, 0, store.ResourceTypeNode,
			[]string{store.GrantActionRead, store.GrantActionUse, store.GrantActionManage}, time.Now().UTC(), nil); err != nil {
			t.Fatal(err)
		}
	}
	paths := []struct {
		path string
		body string
	}{
		{fmt.Sprintf("/api/v1/models/%d/nodes/%s/sync", model.ID, target.UUID), fmt.Sprintf(`{"source_node":%q}`, source.UUID)},
		{fmt.Sprintf("/api/v1/models/%d/nodes/%s/sync/probe", model.ID, target.UUID), fmt.Sprintf(`{"source_node":%q}`, source.UUID)},
		{fmt.Sprintf("/api/v1/models/%d/nodes/%s/sync/cancel", model.ID, target.UUID), `{}`},
	}
	for _, tc := range paths {
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code == http.StatusServiceUnavailable || strings.Contains(rec.Body.String(), "not configured") || rec.Code != http.StatusConflict {
			t.Fatalf("POST %s = %d %s; want the controller's conflict", tc.path, rec.Code, rec.Body)
		}
	}
}
