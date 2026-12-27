package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestTenantCannotReadAnotherTenantsEventTimeline(t *testing.T) {
	st, err := store.Open("file:tenant_event_scope?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	defaultTenant, err := st.DefaultTenant()
	if err != nil {
		t.Fatal(err)
	}
	var tenantB store.Tenant
	if err := st.DB().Create(&store.Tenant{Slug: "event-b", Name: "Event B", Status: store.TenantStatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Where("slug = ?", "event-b").First(&tenantB).Error; err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode("event-scope-node", store.HashToken("event-scope-token"), "event-scope-node")
	if err != nil {
		t.Fatal(err)
	}
	depA, err := st.CreateDeployment(&store.Deployment{TenantID: defaultTenant.ID, Name: "a", NodeID: node.ID, State: store.DeployActive})
	if err != nil {
		t.Fatal(err)
	}
	depB, err := st.CreateDeployment(&store.Deployment{TenantID: tenantB.ID, Name: "b", NodeID: node.ID, State: store.DeployActive})
	if err != nil {
		t.Fatal(err)
	}
	instB, err := st.CreateInstance(&store.Instance{UUID: "event-scope-b", DeploymentID: depB.ID, NodeID: node.ID, State: proto.InstPending})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateInstanceStatus(proto.InstanceStatus{UUID: instB.UUID, State: proto.InstRunning}); err != nil {
		t.Fatal(err)
	}
	h := &apiHandlers{d: Deps{Store: st}}
	withRoute := func(path string, handler http.HandlerFunc) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r = r.WithContext(tenantHTTPRequest(http.MethodGet, path, nil).Context())
		rctx := chi.NewRouteContext()
		if path == "/instances/event-scope-b/events" {
			rctx.URLParams.Add("uuid", "event-scope-b")
		} else {
			rctx.URLParams.Add("id", strconv.FormatUint(uint64(depB.ID), 10))
		}
		r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
		rec := httptest.NewRecorder()
		handler(rec, r)
		return rec
	}
	if rec := withRoute("/instances/event-scope-b/events", h.instanceEvents); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant instance timeline status=%d body=%s", rec.Code, rec.Body)
	}
	if rec := withRoute("/deployments/"+strconv.FormatUint(uint64(depB.ID), 10)+"/events", h.deploymentEvents); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant deployment timeline status=%d body=%s", rec.Code, rec.Body)
	}
	_ = depA
}

func TestTenantTimelinePreservesOwnedHistoryWithoutMixingReusedUUID(t *testing.T) {
	h := newEventsHarness(t, "timeline_reused_uuid")
	defer h.store.Close()
	id := h.instance.DeploymentID
	if err := h.store.DB().Create(&store.InstanceEvent{InstanceUUID: h.instance.UUID, DeploymentID: id, Kind: "error", Message: "owned-history"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.store.DeleteDeployment(id); err != nil {
		t.Fatal(err)
	}
	other := store.Tenant{Name: "Other", Slug: "timeline-other", Status: store.TenantStatusActive}
	if err := h.store.DB().Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	dep, err := h.store.CreateDeployment(&store.Deployment{TenantID: other.ID, Name: "other"})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.DB().Create(&store.InstanceEvent{InstanceUUID: h.instance.UUID, DeploymentID: dep.ID, Kind: "error", Message: "foreign-history"}).Error; err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/instances/events-instance/events", "/api/v1/deployments/" + strconv.Itoa(int(id)) + "/events"} {
		rec := h.get(t, path)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "owned-history") || strings.Contains(rec.Body.String(), "foreign-history") {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
		rec = h.get(t, path+"?before=1")
		if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"items":[]}` {
			t.Errorf("end of cursor %s: %d %s", path, rec.Code, rec.Body)
		}
	}
	if err := h.store.DeleteDeployment(dep.ID); err != nil {
		t.Fatal(err)
	}
	if rec := h.get(t, "/api/v1/deployments/"+strconv.Itoa(int(dep.ID))+"/events"); rec.Code != 404 {
		t.Errorf("foreign tombstone: %d %s", rec.Code, rec.Body)
	}
}
