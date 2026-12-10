package proxy

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/proxy/storeplane"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/server/uxrecord"
)

// An admission refusal names the key that caused it. The caller identity has
// to enter the request context before the gate runs: the token list counts
// these refusals per key, so a record with api_key_id 0 is invisible there.
func TestAdmissionRejectionNamesTheKey(t *testing.T) {
	st, err := store.Open("file:proxy_admission_reject_"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	upstream := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(upstream.Close)

	fullKey, err := st.CreateAPIKey("admission-reject", 0)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := st.ListAPIKeys()
	if err != nil || len(keys) != 1 {
		t.Fatalf("keys = %+v, err = %v", keys, err)
	}
	key := keys[0]
	// One new request a minute. The first request passes the gate and then
	// finds no model, which is not what this test is about; the second is
	// refused by admission.
	if err := st.SetAPIKeyAdmission(key.Prefix, 0, 1); err != nil {
		t.Fatal(err)
	}

	p := New(storeplane.New(st), storeNetworks(st),
		dialTestHub{addr: strings.TrimPrefix(upstream.URL, "http://")},
		slog.New(slog.NewTextHandler(io.Discard, nil)), 0)
	t.Cleanup(p.Close)
	var mu sync.Mutex
	var got []uxrecord.Rejection
	p.SetRejectionSink(func(r uxrecord.Rejection) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, r)
	})

	post := func() int {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"omni"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+fullKey)
		rec := httptest.NewRecorder()
		p.Handler()(rec, req)
		return rec.Code
	}
	if code := post(); code == http.StatusTooManyRequests {
		t.Fatal("the first request was refused; the minute's window should still be open")
	}
	if code := post(); code != http.StatusTooManyRequests {
		t.Fatalf("second request status = %d, want 429", code)
	}

	mu.Lock()
	defer mu.Unlock()
	var admission *uxrecord.Rejection
	for i := range got {
		if got[i].Stage == uxrecord.RejectionAdmission {
			admission = &got[i]
		}
	}
	if admission == nil {
		t.Fatalf("no admission refusal recorded: %+v", got)
	}
	if admission.APIKeyID != key.ID {
		t.Fatalf("admission refusal api_key_id = %d, want %d (the key that was refused)", admission.APIKeyID, key.ID)
	}
	if admission.Code != ErrorTooManyRequests {
		t.Fatalf("admission refusal code = %q, want %q", admission.Code, ErrorTooManyRequests)
	}
}
