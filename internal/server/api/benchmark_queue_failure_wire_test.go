package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/store"
)

func TestQueuedTerminationFailureWireUsesTypedPersistedFacts(t *testing.T) {
	a := newBenchmarkAdmission(t, "queue_failure_wire")
	now := time.Date(2026, 12, 13, 6, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name             string
		targetKind       string
		dep              uint
		instance, origin string
		round            func(uint) store.BenchmarkAdmissionRound
		want             string
	}{
		{name: "expired", origin: "server", round: func(id uint) store.BenchmarkAdmissionRound {
			return store.BenchmarkAdmissionRound{Now: now, MaxWait: time.Hour}
		}, want: `{"code":"BENCHMARK_QUEUE_EXPIRED","params":{"waited_s":7200},"message":"The evaluation waited 7200 s without admission and was canceled at the queue wait limit."}`},
		{name: "deployment gone", targetKind: "instance", dep: 7, instance: "old-instance", origin: "server", round: func(id uint) store.BenchmarkAdmissionRound {
			return store.BenchmarkAdmissionRound{Now: now, MaxWait: 24 * time.Hour, Gone: []store.BenchmarkTargetGone{{RunID: id, What: "deployment", ID: "7"}}}
		}, want: `{"code":"BENCHMARK_TARGET_GONE","params":{"id":"7","what":"deployment"},"message":"The evaluation's deployment 7 was deleted while it was queued."}`},
		{name: "credential refused", origin: "server", round: func(id uint) store.BenchmarkAdmissionRound {
			return store.BenchmarkAdmissionRound{Now: now, MaxWait: 24 * time.Hour, CredentialExpired: []store.BenchmarkCredentialExpired{{RunID: id, Reason: "token_invalid"}}}
		}, want: `{"code":"BENCHMARK_CREDENTIAL_EXPIRED","params":{"reason":"token_invalid"},"message":"The sign-in the evaluation was created with no longer verifies. Sign in again and run it again."}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run, err := a.store.CreateBenchmarkRun(&store.BenchmarkRun{Name: tc.name, TargetKind: tc.targetKind, DeploymentID: tc.dep, InstanceUUID: tc.instance, LoadOrigin: tc.origin, State: "queued", APIKey: "never-expose", CreatedAt: now.Add(-2 * time.Hour)}, store.BenchmarkConflictQueue)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.store.AdmitBenchmarkRuns(tc.round(run.ID)); err != nil {
				t.Fatal(err)
			}
			persisted, err := a.store.GetBenchmarkRun(run.ID)
			if err != nil {
				t.Fatal(err)
			}
			var progress map[string]json.RawMessage
			if err := json.Unmarshal([]byte(persisted.Progress), &progress); err != nil {
				t.Fatal(err)
			}
			if _, ok := progress["params"]; ok {
				t.Fatalf("new queue facts use generic persisted params: %s", persisted.Progress)
			}
			req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/benchmarks/%d", run.ID), nil)
			req.Header.Set("Authorization", "Bearer "+a.token)
			rec := httptest.NewRecorder()
			Router(a.handlers.d).ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET: %d %s", rec.Code, rec.Body)
			}
			var wire map[string]json.RawMessage
			if err := json.Unmarshal(rec.Body.Bytes(), &wire); err != nil {
				t.Fatal(err)
			}
			if got := string(wire["failure"]); got != tc.want {
				t.Fatalf("failure=%s want=%s", got, tc.want)
			}
			if string(wire["ended"]) != "true" || string(wire["can_cancel"]) != "false" || string(wire["can_delete"]) != "true" || string(wire["queue_wait_ms"]) != "null" {
				t.Fatalf("terminal lifecycle flags: %s", rec.Body)
			}
			if strings.Contains(rec.Body.String(), "never-expose") || wire["api_key"] != nil {
				t.Fatal("credential leaked in response")
			}
		})
	}
}
