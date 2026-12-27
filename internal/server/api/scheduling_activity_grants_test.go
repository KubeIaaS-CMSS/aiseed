package api

import (
	"aiseed.ai/aiseed/internal/server/store"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSchedulingActivityChecksTenantAndGrantsOnCacheHit(t *testing.T) {
	r := newTimelineRig(t)
	r.st.AddDeploymentEventCode(r.shared.ID, store.EventKindAutomation, "AUTO_WAKE", map[string]any{"trigger": "request", "instances": []string{"inst-shared"}})
	a := &apiHandlers{d: Deps{Store: r.st, SchedulingActivity: replayActivity{r.st}}}
	const path = "/api/v1/scheduling/activity?window=1h"
	rec := httptest.NewRecorder()
	a.schedulingActivity(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "TENANT_CONTEXT_REQUIRED") {
		t.Errorf("unscoped activity = %d", rec.Code)
	}
	for _, visible := range []bool{true, false} {
		if !visible {
			if err := r.st.RevokeTenantResource(r.shared.TenantID, r.node.ID, store.ResourceTypeNode); err != nil {
				t.Fatal(err)
			}
		}
		rec := httptest.NewRecorder()
		a.schedulingActivity(rec, tenantHTTPRequest(http.MethodGet, path, nil))
		if rec.Code != 200 || strings.Contains(rec.Body.String(), r.node.UUID) != visible {
			t.Errorf("visible=%v activity=%d %s", visible, rec.Code, rec.Body)
		}
	}
}
