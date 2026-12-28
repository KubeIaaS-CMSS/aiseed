package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/internal/server/store"
)

// TestTenantQuotaHardLimitUnderConcurrentHTTPRequests exercises the full HTTP
// router path with simultaneous deployment creates against one quota dimension.
// It asserts that exactly limit requests are accepted, every other request is
// rejected with a stable QUOTA_EXCEEDED conflict, and neither usage nor the
// deployment table can exceed the configured hard limit.
func TestTenantQuotaHardLimitUnderConcurrentHTTPRequests(t *testing.T) {
	_, st := automaticPlacementFixture(t)
	modelID := automaticPlacementModel(t, st)
	router, token := kunlunRouter(t, st)

	const limit = 3
	const attempts = 12
	if err := st.SetTenantQuota(1, store.QuotaDeployments, limit, 1); err != nil {
		t.Fatal(err)
	}

	type outcome struct {
		status int
		code   string
		body   string
	}
	results := make([]outcome, attempts)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range attempts {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			body := fmt.Sprintf(`{"name":"quota-race-%d","served_name":"quota-race-%d","model_id":%d,"engine":"vllm","image":"example/vllm:test","placement_mode":"auto","quick_params":{}}`, i, i, modelID)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/deployments", strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			var parsed struct {
				Code string `json:"code"`
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &parsed)
			results[i] = outcome{rec.Code, parsed.Code, rec.Body.String()}
		}(i)
	}
	close(start)
	wg.Wait()

	created, refused := 0, 0
	for _, r := range results {
		switch {
		case r.status == http.StatusCreated:
			created++
		case r.status == http.StatusConflict && r.code == messages.ErrorQuotaExceeded:
			refused++
		default:
			t.Fatalf("unexpected outcome status=%d code=%q body=%s", r.status, r.code, r.body)
		}
	}
	if created != limit || refused != attempts-limit {
		t.Fatalf("accepted=%d refused=%d, want accepted=%d refused=%d", created, refused, limit, attempts-limit)
	}

	views, err := st.ListTenantQuotas(1)
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range views {
		if view.Dimension != store.QuotaDeployments {
			continue
		}
		if view.Limit != limit || view.Reserved+view.Running != limit {
			t.Fatalf("quota usage=%+v, want limit=%d usage=%d", view, limit, limit)
		}
	}
	rows, err := st.ListDeployments()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != limit {
		t.Fatalf("persisted deployments=%d, want %d", len(rows), limit)
	}
}
