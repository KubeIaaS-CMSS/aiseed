package proxy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/deploy"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestRunSlotsReadOnlyTheEngineCommand(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		slots        int
	}{
		{"comment", "exec vllm serve /m\n# --max-num-seqs 1", 0},
		{"helper", "helper --max-num-seqs 1\nexec vllm serve /m", 0},
		{"multiple engines", "vllm serve /a --max-num-seqs 1 &\nvllm serve /b --max-num-seqs 2", 0},
		{"opaque", "bash /opt/start.sh --max-num-seqs 1", 0},
		{"explicit engine", "helper --max-num-seqs 1\nexec vllm serve /m --max-num-seqs 3", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, mode := range []string{"", string(deploy.CommandManual)} {
				launch := proto.ResolvedLaunch{CommandMode: mode, Entrypoint: []string{"/bin/sh"}, Argv: []string{"-c", tc.script}}
				raw, err := json.Marshal(proto.InstanceDesiredState{ResolvedLaunch: launch})
				if err != nil {
					t.Fatal(err)
				}
				if got := instanceRunSlots(&store.Deployment{TenantID: 1, Engine: deploy.EngineVLLM}, &store.Instance{DesiredStateJSON: string(raw)}); got != tc.slots {
					t.Fatalf("mode %q: slots = %d, want %d", mode, got, tc.slots)
				}
			}
		})
	}
}

func TestAuxiliaryRequestsDoNotFillGenerationSlots(t *testing.T) {
	for _, path := range []string{"/v1/tokenize", "/v1/detokenize"} {
		t.Run(path, func(t *testing.T) {
			rig := newBusyRig(t)
			key, err := rig.st.CreateAPIKey("tokenizer", 0)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan int, 2)
			for range 2 {
				go func() {
					req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"two","prompt":"x","tokens":[1]}`))
					req.Header.Set("Content-Type", "application/json")
					req.Header.Set("Authorization", "Bearer "+key)
					rec := httptest.NewRecorder()
					rig.p.Handler()(rec, req)
					done <- rec.Code
				}()
			}
			rig.waitEntered(t, 2)
			_, target, rejection, _ := rig.p.selectScopedDeploymentInstance(nil, "two", "", declared(0))
			if rejection != nil {
				t.Fatalf("auxiliary requests consumed generation slots: %s", rejection.code)
			}
			rig.p.releaseTarget(target)
			rig.letAll()
			for range 2 {
				if code := <-done; code != http.StatusOK {
					t.Fatalf("auxiliary status = %d", code)
				}
			}
			if got := rig.p.balancer.inflight("two-a"); got != 0 {
				t.Fatalf("leaked %d routing leases", got)
			}
		})
	}
}

func TestProbesOccupySlotsOnlyForGeneration(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		for _, path := range []string{"/v1/tokenize", "/v1/chat/completions"} {
			t.Run(path+map[bool]string{false: "/balanced", true: "/pinned"}[pinned], func(t *testing.T) {
				rig := newBusyRig(t)
				done := make(chan ProbeReply, 2)
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				for range 2 {
					go func() {
						if pinned {
							done <- rig.p.ProbeForInstance(ctx, rig.deployments["two"], "two-a", path, map[string]any{"prompt": "x"})
						} else {
							done <- rig.p.Probe(ctx, rig.deployments["two"], path, map[string]any{"prompt": "x"})
						}
					}()
				}
				rig.waitEntered(t, 2)
				_, target, rejection, _ := rig.p.selectScopedDeploymentInstance(nil, "two", "", declared(0))
				if path == "/v1/tokenize" && rejection != nil {
					t.Fatalf("tokenizer probes consumed generation slots: %s", rejection.code)
				}
				if path != "/v1/tokenize" && (rejection == nil || rejection.code != ErrorModelBusy) {
					t.Fatalf("generation probes did not fill slots: %+v", rejection)
				}
				rig.p.releaseTarget(target)
				rig.letAll()
				for range 2 {
					if reply := <-done; reply.HTTPStatus != http.StatusOK {
						t.Fatalf("probe reply: %+v", reply)
					}
				}
				if got := rig.p.balancer.inflight("two-a"); got != 0 {
					t.Fatalf("leaked %d probe leases", got)
				}
			})
		}
	}
}

func TestRefusedInternalRequestsReleaseRoutingLeases(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		t.Run(map[bool]string{false: "balanced playground", true: "pinned playground"}[pinned], func(t *testing.T) {
			rig := newBusyRig(t)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/playground/v1/not-exposed", strings.NewReader(`{"model":"two"}`))
			if pinned {
				req.Header.Set(instanceHeader, "two-a")
			}
			rec := httptest.NewRecorder()
			rig.p.PlaygroundHandler(nil)(rec, playgroundTestRequest(t, rig.st, req))
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d %s", rec.Code, rec.Body)
			}
			if got := rig.p.balancer.inflight("two-a"); got != 0 {
				t.Fatalf("refused playground request leaked %d leases", got)
			}
		})
	}
	t.Run("probe ownership", func(t *testing.T) {
		rig := newBusyRig(t)
		// Existing databases may contain deployments sharing a served name.
		siblingID := rig.deployments["bare"]
		if err := rig.st.DB().Model(&store.Deployment{TenantID: 1}).Where("id = ?", siblingID).Update("served_name", "two").Error; err != nil {
			t.Fatal(err)
		}
		reply := rig.p.ProbeForInstance(context.Background(), siblingID, "two-a", "/v1/chat/completions", nil)
		if !reply.NoReplica {
			t.Fatalf("cross-deployment probe accepted: %+v", reply)
		}
		if got := rig.p.balancer.inflight("two-a"); got != 0 {
			t.Fatalf("refused probe leaked %d leases", got)
		}
	})
}
