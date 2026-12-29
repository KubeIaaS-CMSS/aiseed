package proxy

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"aiseed.ai/aiseed/internal/server/uxrecord"
)

func TestPublicV1RejectionsAreRecordedBeforeRouting(t *testing.T) {
	p, _, apiKey, _, closeUpstream := newAccountingProxy(t, http.NotFoundHandler())
	defer closeUpstream()
	var mu sync.Mutex
	var got []uxrecord.Rejection
	p.SetRejectionSink(func(r uxrecord.Rejection) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, r)
	})

	post := func(auth, body, priority string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		if priority != "" {
			req.Header.Set(priorityClassHeader, priority)
		}
		rec := httptest.NewRecorder()
		p.Handler()(rec, req)
		return rec
	}

	cases := []struct {
		name   string
		auth   string
		body   string
		prio   string
		status int
		stage  uxrecord.RejectionStage
		code   string
	}{
		{name: "invalid api key", auth: "not-the-key", body: `{"model":"omni"}`, status: http.StatusUnauthorized, stage: uxrecord.RejectionAuthentication, code: ErrorInvalidAPIKey},
		{name: "missing model", auth: apiKey, body: `{}`, status: http.StatusBadRequest, stage: uxrecord.RejectionRequestInput, code: ErrorModelRequired},
		{name: "unknown priority class", auth: apiKey, body: `{"model":"omni"}`, prio: "platinum", status: http.StatusBadRequest, stage: uxrecord.RejectionPriority, code: ErrorPriorityClassUnknown},
		{name: "unknown model", auth: apiKey, body: `{"model":"nope"}`, status: http.StatusNotFound, stage: uxrecord.RejectionRouting, code: ErrorModelNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := post(tc.auth, tc.body, tc.prio)
			if rec.Code != tc.status {
				t.Fatalf("status = %d body=%s", rec.Code, rec.Body)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(got) != 1 {
				t.Fatalf("rejections = %+v", got)
			}
			r := got[0]
			got = nil
			if r.ID == "" || r.ID != rec.Header().Get("X-Request-ID") {
				t.Fatalf("request id = %q, response id = %q", r.ID, rec.Header().Get("X-Request-ID"))
			}
			if r.Path != "/v1/chat/completions" || r.Source != uxrecord.SourceAPI || r.Status != tc.status ||
				r.Stage != tc.stage || r.Code != tc.code {
				t.Fatalf("rejection = %+v", r)
			}
			if tc.auth == apiKey && r.APIKeyID == 0 {
				t.Fatalf("a valid key was not named: %+v", r)
			}
			if tc.auth != apiKey && (r.APIKeyID != 0 || r.UserID != 0) {
				t.Fatalf("an invalid key named a caller: %+v", r)
			}
		})
	}
}

func TestModelsHandlerRecordsAuthenticationRejections(t *testing.T) {
	p, _, _, _, closeUpstream := newAccountingProxy(t, http.NotFoundHandler())
	defer closeUpstream()
	var got []uxrecord.Rejection
	p.SetRejectionSink(func(r uxrecord.Rejection) { got = append(got, r) })

	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer nope")
	rec := httptest.NewRecorder()
	p.ModelsHandler()(rec, req)

	if rec.Code != http.StatusUnauthorized || len(got) != 1 {
		t.Fatalf("status = %d, rejections = %+v", rec.Code, got)
	}
	if got[0].Path != "/v1/models" || got[0].Stage != uxrecord.RejectionAuthentication ||
		got[0].Code != ErrorInvalidAPIKey || got[0].APIKeyID != 0 || got[0].UserID != 0 {
		t.Fatalf("rejection = %+v", got[0])
	}
}

func TestKeyInformationRecordsAuthenticationRejectionsWithResponseIdentity(t *testing.T) {
	p, _, _, _, closeUpstream := newAccountingProxy(t, http.NotFoundHandler())
	defer closeUpstream()
	var got []uxrecord.Rejection
	p.SetRejectionSink(func(r uxrecord.Rejection) { got = append(got, r) })
	req := httptest.NewRequest(http.MethodGet, KeyPath, nil)
	req.Header.Set("Authorization", "Bearer invalid-key")
	rec := httptest.NewRecorder()
	p.KeyHandler()(rec, req)
	if rec.Code != http.StatusUnauthorized || len(got) != 1 {
		t.Fatalf("status = %d, rejections = %+v", rec.Code, got)
	}
	if got[0].ID == "" || got[0].ID != rec.Header().Get("X-Request-ID") || got[0].Path != KeyPath ||
		got[0].Stage != uxrecord.RejectionAuthentication || got[0].Code != ErrorInvalidAPIKey || got[0].APIKeyID != 0 || got[0].UserID != 0 {
		t.Fatalf("rejection = %+v, response id = %q", got[0], rec.Header().Get("X-Request-ID"))
	}
}

func TestInternalRoutingFailuresAndUpstreamErrorsAreNotRejections(t *testing.T) {
	upstream := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"client error"}`))
	})
	p, _, apiKey, _, closeUpstream := newAccountingProxy(t, upstream)
	defer closeUpstream()
	var got []uxrecord.Rejection
	p.SetRejectionSink(func(r uxrecord.Rejection) { got = append(got, r) })

	// In-process traffic is not a public /v1 entry, so a route miss is not
	// a rejection diagnostic.
	reply := p.Do(t.Context(), uxrecord.Caller{TenantID: proxyTestTenant(t, storeOf(p.store)), Source: uxrecord.SourceBatch}, "/v1/chat/completions", []byte(`{"model":"nope"}`))
	if reply.Status != http.StatusNotFound {
		t.Fatalf("in-process status = %d", reply.Status)
	}
	if len(got) != 0 {
		t.Fatalf("in-process rejection = %+v", got)
	}

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"omni"}`))
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	p.Handler()(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("upstream status = %d", rec.Code)
	}
	if len(got) != 0 {
		t.Fatalf("upstream error became a rejection: %+v", got)
	}
}
