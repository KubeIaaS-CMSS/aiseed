package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/agent/runtime"
	"aiseed.ai/aiseed/internal/proto"
)

func TestRespondsHealthUsesFirstResponseDuringStartupAndRunning(t *testing.T) {
	for _, target := range []string{"/health", "/failed", "http://127.0.0.1:1/unreachable"} {
		t.Run(target, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/health" {
					http.Redirect(w, r, target, http.StatusFound)
					return
				}
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer server.Close()
			spec := runningSpec("redirect", serverPort(t, server))
			spec.HealthProbe = proto.HealthProbeResponds
			client := server.Client()
			resp, err := probeEngineHealth(t.Context(), spec, client, 0, time.Millisecond)
			if err != nil {
				t.Errorf("running probe refused first 302: %v", err)
			} else {
				resp.Body.Close()
				if resp.StatusCode != http.StatusFound {
					t.Errorf("followed redirect: HTTP %d", resp.StatusCode)
				}
			}
			if client.CheckRedirect != nil {
				t.Fatal("probe mutated caller's client")
			}
			driver := newLivenessDriver()
			e, log := newLivenessEngine(t, driver)
			id, err := driver.Run(t.Context(), runtime.WorkloadSpec{Name: containerName(spec.UUID)})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if !e.probeAndReport(ctx, spec, id) {
				t.Fatalf("startup refused first 302: %+v", log.snapshot())
			}
		})
	}
}

func TestDefaultHealthStillFollowsRedirectsToStrict200(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			http.Redirect(w, r, "/ready", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	resp, err := probeEngineHealth(t.Context(), runningSpec("strict", serverPort(t, server)), server.Client(), 0, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("default probe stopped at redirect: %d", resp.StatusCode)
	}
}
