package app

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/logsvl"
	"aiseed.ai/aiseed/internal/server/tsdb"
)

func TestRunDrainsSelfLogsWithoutWaitingForVictoriaRetryAfter(t *testing.T) {
	for _, refuse := range []bool{false, true} {
		name := "healthy"
		if refuse {
			name = "refused"
		}
		t.Run(name, func(t *testing.T) {
			var unavailable atomic.Bool
			unavailable.Store(refuse)
			attempted := make(chan struct{})
			var attemptedOnce sync.Once
			accepted := make(chan string, 8)
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/insert/jsonline" {
					http.NotFound(w, r)
					return
				}
				attemptedOnce.Do(func() { close(attempted) })
				if unavailable.Load() {
					w.Header().Set("Retry-After", "30")
					http.Error(w, "storage is read-only", http.StatusServiceUnavailable)
					return
				}
				body, err := gzip.NewReader(r.Body)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				defer body.Close()
				payload, err := io.ReadAll(body)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				accepted <- string(payload)
				w.WriteHeader(http.StatusNoContent)
			}))
			defer endpoint.Close()
			a, _, cancel, done := startShutdownTestApp(t)
			defer cancel()
			if err := a.logsVL.Configure(endpoint.URL, nil); err != nil {
				t.Fatal(err)
			}
			// Failure cleanup must also interrupt the old implementation's
			// backoff, otherwise App.Close would conceal this regression by
			// hanging until the server's full Retry-After budget elapses.
			finished := false
			t.Cleanup(func() {
				if !finished {
					_ = a.logsVL.Close()
					select {
					case <-done:
					case <-time.After(5 * time.Second):
						t.Error("Run stayed blocked after write retries were interrupted")
					}
				}
			})
			const marker = "last server log before shutdown"
			slog.New(a.selfLog).Error(marker)
			cancel()
			select {
			case <-attempted:
			case <-time.After(3 * time.Second):
				t.Fatal("final self-log drain never reached VictoriaLogs")
			}
			select {
			case err := <-done:
				finished = true
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("Run waited on VictoriaLogs Retry-After before joining its producers")
			}
			if refuse {
				stats := a.logsVL.WriteStats()
				if stats.Spooled != 1 || stats.SpoolFiles != 1 || stats.Dropped != 0 {
					t.Fatalf("final self-log must survive shutdown in the spool: %+v", stats)
				}
			}
			if err := a.Close(); err != nil {
				t.Fatal(err)
			}
			if refuse {
				// A fresh owner must recover the exact final batch after restart.
				unavailable.Store(false)
				reopened := logsvl.NewWithSpool(logsvl.Options{ReadPrivateHosts: func() []string {
					return []string{"127.0.0.1"}
				}}, filepath.Join(a.cfg.DataDir, "log-spool"), 0)
				defer reopened.Close()
				if err := reopened.Configure(endpoint.URL, nil); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case payload := <-accepted:
				if !strings.Contains(payload, marker) || !strings.Contains(payload, `"source":"server"`) {
					t.Fatalf("final self-log payload was lost or changed: %s", payload)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("healthy endpoint did not receive the final self-log")
			}
		})
	}
}

func TestRunStopsVictoriaRetriesBeforeJoiningAcceptedHandlers(t *testing.T) {
	attempted := make(chan struct{})
	var once sync.Once
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/import" {
			http.NotFound(w, r)
			return
		}
		once.Do(func() { close(attempted) })
		w.Header().Set("Retry-After", "30")
		http.Error(w, "storage is read-only", http.StatusServiceUnavailable)
	}))
	defer endpoint.Close()
	a, _ := newTestApp(t, "aiseed-test-password-2026")
	if err := a.metricsVM.Configure(endpoint.URL, nil); err != nil {
		t.Fatal(err)
	}
	a.http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.obs.TSDB().WriteBatch([]tsdb.Sample{{Metric: "shutdown_final", Value: 1, TimeMS: 1}}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	finished := false
	t.Cleanup(func() {
		if !finished {
			a.metricsVM.StopRetries()
			select {
			case <-done:
			case <-time.After(7 * time.Second):
				t.Error("Run stayed blocked after metrics retries were interrupted")
			}
		}
	})
	deadline := time.Now().Add(3 * time.Second)
	for a.Addr() == "127.0.0.1:0" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	requestDone := make(chan int, 1)
	go func() {
		response, err := (&http.Client{Timeout: 10 * time.Second}).Get("http://" + a.Addr() + "/")
		if err != nil {
			requestDone <- 0
			return
		}
		defer response.Body.Close()
		requestDone <- response.StatusCode
	}()
	select {
	case <-attempted:
	case <-time.After(3 * time.Second):
		t.Fatal("accepted handler did not attempt its final write")
	}
	cancel()
	select {
	case err := <-done:
		finished = true
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run waited for a handler that was waiting on VictoriaMetrics retries")
	}
	if code := <-requestDone; code != http.StatusNoContent {
		t.Fatalf("accepted handler did not finish gracefully: HTTP %d", code)
	}
	if stats := a.metricsVM.WriteStats(); stats.Spooled < 1 || stats.SpoolFiles < 1 || stats.Dropped != 0 {
		t.Fatalf("accepted handler's last write was lost: %+v", stats)
	}
	files, err := filepath.Glob(filepath.Join(a.cfg.DataDir, "metric-spool", "*.import"))
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, file := range files {
		payload, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(payload)), "\n") {
			var row struct {
				Metric     map[string]string `json:"metric"`
				Values     []float64         `json:"values"`
				Timestamps []int64           `json:"timestamps"`
			}
			if err := json.Unmarshal([]byte(line), &row); err != nil {
				t.Fatal(err)
			}
			if row.Metric["__name__"] == "shutdown_final" {
				found++
				if len(row.Values) != 1 || row.Values[0] != 1 || len(row.Timestamps) != 1 || row.Timestamps[0] != 1 {
					t.Fatalf("accepted handler's sample changed: %+v", row)
				}
			}
		}
	}
	if found != 1 {
		t.Fatalf("final handler sample occurs %d times in the persisted spool, want 1", found)
	}
}
