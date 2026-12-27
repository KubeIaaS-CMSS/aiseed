package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/modelmeta"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestTenantObservationRequiresScope(t *testing.T) {
	h := &apiHandlers{d: Deps{Store: managementSessionTestStore(t), MetricsQuery: func(string, map[string]string, int64, int64, int64) ([]dto.MonitorSeries, error) {
		t.Error("unscoped request reached metrics")
		return nil, nil
	}}}
	r := httptest.NewRequest(http.MethodGet, "/?metric=example", nil)
	w := httptest.NewRecorder()
	h.metricsQuery(w, r)
	if w.Code != http.StatusConflict {
		t.Errorf("metrics: %d", w.Code)
	}
	if h.eventVisibleToTenant(r, bus.Event{Topic: "node", Key: "ungranted"}) {
		t.Error("unscoped event")
	}
	for _, req := range []*http.Request{r, tenantHTTPRequest(http.MethodGet, "/", nil)} {
		w = httptest.NewRecorder()
		if h.ensureTenantDeployment(w, req, 99999) || (w.Code != http.StatusConflict && w.Code != http.StatusNotFound) {
			t.Errorf("unknown deployment: %d", w.Code)
		}
	}
}

func TestTenantMetricLabelsMustAllMatch(t *testing.T) {
	st := managementSessionTestStore(t)
	dep, err := st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "metrics-owner"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateInstance(&store.Instance{UUID: "my-instance", DeploymentID: dep.ID}); err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode("metric-node", store.HashToken("metric-node"), "n")
	if err != nil {
		t.Fatal(err)
	}
	grantTestNode(t, st, node)
	run := store.BenchmarkRun{TenantID: 1, Name: "owned"}
	if err := st.DB().Create(&run).Error; err != nil {
		t.Fatal(err)
	}
	h := &apiHandlers{d: Deps{Store: st}}
	rows := []dto.MonitorSeries{
		{Labels: map[string]string{"tenant_id": "1", "instance": "my-instance", "deployment": strconv.Itoa(int(dep.ID))}},
		{Labels: map[string]string{"benchmark": strconv.Itoa(int(run.ID)), "node": "server"}},
		{Labels: map[string]string{"tenant_id": "1", "instance": "other"}},
		{Labels: map[string]string{"tenant_id": "1", "node": "ungranted"}},
		{Labels: map[string]string{"deployment": "99999", "instance": "my-instance"}},
		{Labels: map[string]string{"node": node.UUID, "benchmark": "99999"}},
		{Labels: map[string]string{"tenant_id": "2", "instance": "my-instance"}},
		{Labels: map[string]string{}},
	}
	got, err := h.filterMetricSeriesForTenant(rows, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Labels["instance"] != "my-instance" || got[1].Labels["benchmark"] == "" {
		t.Errorf("metrics: %+v", got)
	}
	if got, err := h.filterMetricSeriesForTenant(rows, 0); !errors.Is(err, store.ErrTenantContextRequired) || len(got) != 0 {
		t.Error("missing tenant returned metrics")
	}
}

func TestQuickMetadataCompletionCannotRestoreDeletedModel(t *testing.T) {
	for _, replace := range []bool{false, true} {
		st := managementSessionTestStore(t)
		m, err := st.UpsertModel(&store.Model{TenantID: 1, Source: "huggingface", SourceID: "org/late"})
		if err != nil {
			t.Fatal(err)
		}
		fetched := false
		h := apiHandlers{d: Deps{Store: st, FetchModelMeta: func(context.Context, string, string, string, string, []string) (*modelmeta.Meta, error) {
			fetched = true
			if err := st.DeleteModel(m.ID); err != nil {
				t.Fatal(err)
			}
			if replace {
				if _, err := st.UpsertModel(&store.Model{TenantID: 1, Source: m.Source, SourceID: m.SourceID, WeightBytes: 7}); err != nil {
					t.Fatal(err)
				}
			}
			return &modelmeta.Meta{WeightBytes: 42}, nil
		}}}
		h.refreshQuickRegisteredMetadata(m.ID, 1)
		got, err := st.FindModelBySourceIDForTenant(1, m.SourceID, m.Source)
		if !fetched || (!replace && !errors.Is(err, store.ErrNotFound)) || (replace && (err != nil || got.WeightBytes != 7)) {
			t.Errorf("replace=%v got=%+v err=%v", replace, got, err)
		}
	}
}

func TestTenantMetricCardsAndOverviewFollowRevocation(t *testing.T) {
	st := managementSessionTestStore(t)
	n, err := st.RegisterNode("metric-card-node", store.HashToken("metric-card-node"), "n")
	if err != nil {
		t.Fatal(err)
	}
	grantTestNode(t, st, n)
	cards := []store.GPU{{NodeID: n.ID, UUID: "gpu-a", Ident: "a", Index: 0}, {NodeID: n.ID, UUID: "gpu-b", Ident: "b", Index: 1}}
	if err := st.DB().Create(&cards).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := st.GrantTenantResource(1, cards[0].ID, 1, store.ResourceTypeGPU, []string{store.GrantActionRead}, time.Time{}, nil); err != nil {
		t.Fatal(err)
	}
	h := &apiHandlers{d: Deps{Store: st, Bus: st.Bus}}
	rows := []dto.MonitorSeries{
		{Labels: map[string]string{"node": n.UUID, "gpu": "0", "gpu_uuid": "gpu-a"}},
		{Labels: map[string]string{"node": n.UUID, "gpu": "1"}},
		{Labels: map[string]string{"node": n.UUID, "gpu": "0", "gpu_uuid": "gpu-b"}},
	}
	got, err := h.filterMetricSeriesForTenant(rows, 1)
	if err != nil || len(got) != 1 || got[0].Labels["gpu_uuid"] != "gpu-a" {
		t.Fatalf("cards: %+v %v", got, err)
	}
	ctx := tenantTestContext(t.Context())
	if snap, err := h.currentOverviewForContext(ctx); err != nil || snap.summary.Nodes != 1 {
		t.Fatalf("before revoke: %+v %v", snap, err)
	}
	if err := st.RevokeTenantResource(1, cards[0].ID, store.ResourceTypeGPU); err != nil {
		t.Fatal(err)
	}
	if got, err := h.filterMetricSeriesForTenant(rows, 1); err != nil || len(got) != 0 {
		t.Errorf("after card revoke: %+v %v", got, err)
	}
	if err := st.RevokeTenantResource(1, n.ID, store.ResourceTypeNode); err != nil {
		t.Fatal(err)
	}
	if snap, err := h.currentOverviewForContext(ctx); err != nil || snap.summary.Nodes != 0 {
		t.Fatalf("after revoke: %+v %v", snap, err)
	}
}

func TestTenantMonitorSeriesRechecksNamedGroups(t *testing.T) {
	st, signer, token := monitorTestToken(t)
	node, err := st.RegisterNode("redacted-node", store.HashToken("redacted-node"), "foreign-host")
	if err != nil {
		t.Fatal(err)
	}
	grantTestNode(t, st, node)
	if err := st.RevokeTenantResource(1, node.ID, store.ResourceTypeNode); err != nil {
		t.Fatal(err)
	}
	foreign := store.Tenant{Slug: "metric-other", Name: "Other", Status: store.TenantStatusActive}
	if err := st.DB().Create(&foreign).Error; err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeployment(&store.Deployment{TenantID: foreign.ID, Name: "foreign-name"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteDeployment(dep.ID); err != nil {
		t.Fatal(err)
	}
	for by, value := range map[string]string{"node": node.UUID, "deployment": strconv.Itoa(int(dep.ID)), "instance": "missing"} {
		svc := &fakeMonitorService{series: []dto.MonitorSeries{{Labels: map[string]string{by: value}, Points: []dto.Point{{1000, 13}}}}}
		h := Router(Deps{Store: st, AuthSigner: signer, Monitor: svc})
		req := httptest.NewRequest("GET", "/api/v1/monitor/series?metric=example&by="+by, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var rows []dto.MonitorSeries
		if w.Code != 200 || unmarshalList(w.Body.Bytes(), &rows) != nil || len(rows) != 0 {
			t.Errorf("%s = %d %s", by, w.Code, w.Body)
		}
	}
}
