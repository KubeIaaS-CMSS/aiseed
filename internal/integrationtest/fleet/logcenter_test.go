package fleet

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSampleLogReadsRejectsHistogramFailures(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		wantError  bool
	}{{"http", "", 404, true}, {"empty", `{"items":[],"total":0}`, 200, true}, {"wrong-count", `{"items":[{"start_ms":120000,"counts":{"info":0}}],"total":1}`, 200, true}, {"success", `{"items":[{"start_ms":120000,"counts":{"info":1}}],"total":1}`, 200, false}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/logs/search":
					fmt.Fprint(w, `{"items":[{"id":0,"time_ms":120001,"instance":"i","node":"n","level":"info","source":"instance","line":"hello"}]}`)
				case "/api/v1/logs/histogram":
					w.WriteHeader(tc.status)
					fmt.Fprint(w, tc.body)
					cancel()
				}
			}))
			defer srv.Close()
			report := SampleLogReads(ctx, &Client{base: srv.URL, http: srv.Client()}, time.Second)
			if (report.WireError != "") != tc.wantError {
				t.Fatalf("error=%q, wantError=%v", report.WireError, tc.wantError)
			}
			want := 1
			if tc.wantError {
				want = 0
			}
			if report.Histogram.Count() != want {
				t.Fatalf("successful histogram latency count=%d, want %d", report.Histogram.Count(), want)
			}
		})
	}
}
