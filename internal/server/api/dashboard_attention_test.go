package api

import (
	"aiseed.ai/aiseed/internal/server/bus"

	"encoding/json"
	"fmt"
	"gorm.io/gorm"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestDashboardFailedModelAttentionMatchesFilteredList(t *testing.T) {
	f := newModelListFixture(t)
	page := f.page(t, "page=1&presence=failed")
	if got := modelNames(page); !reflect.DeepEqual(got, []string{"bge-m3"}) {
		t.Fatalf("failed filter matches %v", got)
	}
	rec := httptest.NewRecorder()
	f.handler.dashboardSummary(rec, tenantHTTPRequest(http.MethodGet, "/api/v1/dashboard/summary", nil))
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var out struct {
		Attention struct {
			Groups []struct {
				Key   string `json:"key"`
				Count *int   `json:"count"`
				Href  string `json:"href"`
			} `json:"groups"`
		} `json:"attention"`
		Models struct{ Total, Ready, Preparing, Failed int } `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Attention.Groups) != 8 {
		t.Fatalf("attention wire %s", rec.Body)
	}
	found := false
	for _, g := range out.Attention.Groups {
		if g.Key == "failedModels" {
			found = true
			if g.Count == nil || *g.Count != page.Total || g.Href != "/models?presence=failed" {
				t.Fatalf("attention %+v list total %d", g, page.Total)
			}
		}
	}
	if !found || out.Models.Total != 3 || out.Models.Ready != 1 || out.Models.Preparing != 1 || out.Models.Failed != 1 {
		t.Fatalf("models/attention %s", rec.Body)
	}
}

func TestDashboardProviderAttentionFiltersInvalidWithinCategory(t *testing.T) {
	rig := newTokenRig(t)
	defer rig.st.Close()
	var tenant store.Tenant
	if err := rig.st.DB().Where("slug = ?", "default").First(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	for _, p := range []store.Provider{{TenantID: tenant.ID, Name: "public-bad", Kind: "runpod", State: "invalid"}, {TenantID: tenant.ID, Name: "public-good", Kind: "runpod", State: "valid"}, {TenantID: tenant.ID, Name: "private-bad", Kind: "zstack", State: "invalid"}} {
		if err := rig.st.DB().Create(&p).Error; err != nil {
			t.Fatal(err)
		}
	}
	rec := rig.do(rig.session, "GET", "/api/v1/providers?state=invalid&category=public_cloud", "")
	var list dto.List[struct {
		Name string `json:"name"`
	}]
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 200 || len(list.Items) != 1 || list.Items[0].Name != "public-bad" {
		t.Fatalf("provider filter %d %s", rec.Code, rec.Body)
	}
	assertAttentionCount(t, rig, "invalidPublicClouds", 1)
	assertAttentionCount(t, rig, "invalidPrivateClouds", 1)
	for _, q := range []string{"state=bogus", "category=bogus", "state=invalid,"} {
		if rec := rig.do(rig.session, "GET", "/api/v1/providers?"+q, ""); rec.Code != 400 {
			t.Fatalf("invalid filter %s = %d", q, rec.Code)
		}
	}
}

func TestDashboardStorageAttentionExcludesOfflineAndOutOfScope(t *testing.T) {
	rig := newTokenRig(t)
	defer rig.st.Close()
	online, _ := rig.st.RegisterNode("attention-online", store.HashToken("on"), "online")
	offline, _ := rig.st.RegisterNode("attention-offline", store.HashToken("off"), "offline")
	if err := rig.st.DB().Model(&store.Node{}).Where("id = ?", online.ID).Update("state", store.NodeStateOnline).Error; err != nil {
		t.Fatal(err)
	}
	if err := rig.st.DB().Model(&store.Node{}).Where("id = ?", offline.ID).Update("state", store.NodeStateOffline).Error; err != nil {
		t.Fatal(err)
	}
	for _, s := range []store.Storage{{Name: "problem", Type: "nfs", Enabled: true, AllNodes: true}, {Name: "ready", Type: "nfs", Enabled: true, AllNodes: true}, {Name: "outside", Type: "nfs", Enabled: true}, {Name: "disabled", Type: "nfs", Enabled: false, AllNodes: true}} {
		if err := rig.st.DB().Create(&s).Error; err != nil {
			t.Fatal(err)
		}
		grantStorageTestResource(t, rig.st, store.ResourceTypeStorage, s.ID, store.GrantActionRead)
		if s.Name == "ready" {
			rig.st.DB().Create(&store.StorageNodeState{StorageID: s.ID, NodeID: online.ID, State: "ready"})
		}
	}
	grantStorageTestResource(t, rig.st, store.ResourceTypeNode, online.ID, store.GrantActionRead)
	grantStorageTestResource(t, rig.st, store.ResourceTypeNode, offline.ID, store.GrantActionRead)
	rec := rig.do(rig.session, "GET", "/api/v1/storages?attention=problem", "")
	var list dto.List[dto.Storage]
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 200 || len(list.Items) != 3 || list.Items[0].Name != "default" || list.Items[1].Name != "disabled" || list.Items[2].Name != "problem" {
		t.Fatalf("storage filter %d %s", rec.Code, rec.Body)
	}
	assertAttentionCount(t, rig, "problemStorages", len(list.Items))
	if rec := rig.do(rig.session, "GET", "/api/v1/storages?attention=bogus", ""); rec.Code != 400 {
		t.Fatalf("invalid storage filter %d", rec.Code)
	}
}

func TestDashboardServiceAttentionMatchesFilteredMonitor(t *testing.T) {
	fake := &fakeMonitorService{overview: dto.MonitorOverview{Services: []dto.MonitorServiceRow{
		{DeploymentID: 1, State: "running", Health: dto.DeploymentHealth{Status: "failed"}},
		{DeploymentID: 2, State: "running", Health: dto.DeploymentHealth{Status: "timeout"}},
		{DeploymentID: 3, State: "running", Health: dto.DeploymentHealth{Status: "no_replica"}},
		{DeploymentID: 4, State: "stopped", Health: dto.DeploymentHealth{Status: "failed"}},
		{DeploymentID: 5, State: "running", Health: dto.DeploymentHealth{Status: "ok"}},
	}}}
	rig := newTokenRig(t, func(d *Deps) { d.Monitor = fake })
	defer rig.st.Close()
	rec := rig.do(rig.session, "GET", "/api/v1/monitor/overview?attention=failed", "")
	var out dto.MonitorOverview
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 200 || len(out.Services) != 3 {
		t.Fatalf("filtered monitor %d %s", rec.Code, rec.Body)
	}
	assertAttentionCount(t, rig, "failedServices", len(out.Services))
	if len(fake.overview.Services) != 5 {
		t.Fatal("filter mutated monitor snapshot")
	}
	if rec := rig.do(rig.session, "GET", "/api/v1/monitor/overview?attention=bogus", ""); rec.Code != 400 {
		t.Fatalf("invalid attention %d", rec.Code)
	}
}

func TestDashboardTokenAttentionMatchesBothScopedLists(t *testing.T) {
	rig := newTokenRig(t)
	defer rig.st.Close()
	for _, route := range []string{"apikeys", "platform-tokens"} {
		for _, days := range []int{2, 20} {
			deadline := time.Now().UTC().Add(time.Duration(days) * 24 * time.Hour).Format(time.RFC3339)
			rec := rig.do(rig.session, "POST", "/api/v1/"+route, `{"name":"attention","expires_at":"`+deadline+`"}`)
			if rec.Code != 201 {
				t.Fatalf("create %s: %d %s", route, rec.Code, rec.Body)
			}
		}
	}
	total := 0
	for _, route := range []string{"apikeys", "platform-tokens"} {
		rec := rig.do(rig.session, "GET", "/api/v1/"+route+"?expiry=expiring", "")
		var list struct {
			Items []json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		if rec.Code != 200 || len(list.Items) != 1 {
			t.Fatalf("filtered %s: %d %s", route, rec.Code, rec.Body)
		}
		total += len(list.Items)
		if rec := rig.do(rig.session, "GET", "/api/v1/"+route+"?expiry=bogus", ""); rec.Code != 400 {
			t.Fatalf("invalid expiry %s = %d", route, rec.Code)
		}
	}
	rec := rig.do(rig.session, "GET", "/api/v1/dashboard/summary", "")
	var summary dto.DashboardSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Attention.Groups[0].Count == nil || *summary.Attention.Groups[0].Count != total {
		t.Fatalf("token count %s", rec.Body)
	}
	credential := rig.mint("read")
	rec = rig.do(credential, "GET", "/api/v1/dashboard/summary", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Attention.Groups[0].Count != nil || summary.Attention.Groups[0].Href != "" {
		t.Fatalf("credential token metadata %s", rec.Body)
	}
	assertAttentionCount(t, rig, "expiringTokens", total)
}

func TestDashboardFactsCacheBoundsChurnAndRefreshesWithoutEvents(t *testing.T) {
	f := newModelListFixture(t)
	events := bus.New()
	f.handler.d.Bus = events
	reads := 0
	if err := f.handler.d.Store.DB().Callback().Query().After("gorm:query").Register("test:dashboard-provider-reads", func(tx *gorm.DB) {
		if tx.Statement.Table == "providers" {
			reads++
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.handler.d.Store.DB().Callback().Query().Remove("test:dashboard-provider-reads") })
	read := func() dto.DashboardSummary {
		t.Helper()
		out, err := f.handler.currentDashboardFacts(tenantTestContext(t.Context()), nil)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	first := read()
	if len(first.Attention.Groups) != 8 || reads != 1 {
		t.Fatalf("initial reads %d", reads)
	}
	for i := 0; i < 200; i++ {
		events.PublishChange("provider", fmt.Sprint(i), "changed")
		read()
	}
	if reads != 1 {
		t.Fatalf("event churn rebuilt snapshot %d times", reads)
	}
	f.handler.overview.dashboard.at = time.Now().Add(-3 * time.Second)
	read()
	if reads != 2 {
		t.Fatalf("generation after floor: %d", reads)
	}
	f.handler.overview.dashboard.at = time.Now().Add(-11 * time.Second)
	read()
	if reads != 3 {
		t.Fatalf("TTL without event: %d", reads)
	}
}

func TestTokenExpiryAttentionPredicateBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		duration time.Duration
		want     bool
	}{{-time.Second, false}, {0, false}, {time.Second, true}, {tokenNoticeWindow - time.Nanosecond, true}, {tokenNoticeWindow, false}, {tokenNoticeWindow + time.Second, false}} {
		deadline := now.Add(tc.duration)
		if got := tokenIsExpiring(&deadline, now); got != tc.want {
			t.Fatalf("%s = %v", tc.duration, got)
		}
	}
	if tokenIsExpiring(nil, now) {
		t.Fatal("no deadline is not expiring")
	}
}

func assertAttentionCount(t *testing.T, rig *tokenRig, key string, count int) {
	t.Helper()
	rec := rig.do(rig.session, "GET", "/api/v1/dashboard/summary", "")
	var summary dto.DashboardSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	for _, group := range summary.Attention.Groups {
		if group.Key == key {
			if group.Count == nil || *group.Count != count {
				t.Fatalf("%s = %+v, expected %d", key, group, count)
			}
			return
		}
	}
	t.Fatalf("missing group %s: %s", key, rec.Body)
}
