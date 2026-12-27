package api

import (
	"aiseed.ai/aiseed/internal/server/store"
	"net/http"
	"strings"
	"testing"
)

func TestSchedulingHistoryRechecksReferencesAfterGrantChange(t *testing.T) {
	r := newScheduleRig(t)
	other := &store.Tenant{Slug: "history-other", Name: "History other", Status: store.TenantStatusActive}
	if err := r.st.DB().Create(other).Error; err != nil {
		t.Fatal(err)
	}
	dep, err := r.st.CreateDeployment(&store.Deployment{TenantID: other.ID, Name: "other-target", ServedName: "other-target", Engine: "vllm", State: store.DeployActive})
	if err != nil {
		t.Fatal(err)
	}
	n := store.Node{UUID: "node-hidden-after-revoke", Name: "private-node"}
	if err := r.st.DB().Create(&n).Error; err != nil {
		t.Fatal(err)
	}
	grantTestNode(t, r.st, &n)
	r.st.AddDeploymentEventCode(r.plain.ID, store.EventKindAutomation, "AUTO_SLEEP", map[string]any{"trigger": "preempt", "for_deployment": dep.ID, store.EventParamNodeUUIDs: []string{n.UUID}, "node": n.UUID, "nodes": []string{n.Name}})
	status, items, body := r.history(t, r.session, "")
	if status != http.StatusOK || len(items) != 1 || !strings.Contains(body, n.Name) {
		t.Fatalf("authorized node absent: %s", body)
	}
	if strings.Contains(body, "for_deployment") || items[0]["target"] != nil {
		t.Errorf("foreign target: %s", body)
	}
	if err := r.st.RevokeTenantResource(r.plain.TenantID, n.ID, store.ResourceTypeNode); err != nil {
		t.Fatal(err)
	}
	status, items, body = r.history(t, r.session, "")
	if status != http.StatusOK || len(items) != 1 || strings.Contains(body, n.UUID) || strings.Contains(body, n.Name) || items[0]["nodes"] != nil {
		t.Fatalf("revoked node: %s", body)
	}
}
