package api

import (
	routeimpact "aiseed.ai/aiseed/internal/server/aihelper"
	"strings"
	"testing"
)

func TestEveryRouteHasExplicitImpact(t *testing.T) {
	routes, err := RouteInventory(Router(Deps{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range routes {
		fields := strings.Fields(route)
		if routeimpact.Classify(fields[0], fields[1]) == "" {
			t.Errorf("unclassified route: %s", route)
		}
	}
	if routeimpact.Classify("POST", "/api/v1/future") != "" {
		t.Fatal("unknown routes must fail closed")
	}
}

func TestRouteImpactBoundaries(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		want         routeimpact.Impact
	}{
		{"POST", "/api/v1/evaluate", routeimpact.Read},
		{"GET", "/api/v1/models/{id}/deletion-preview", routeimpact.Read},
		{"GET", "/api/v1/nodes/{uuid}/deletion-preview", routeimpact.Read},
		{"POST", "/api/v1/models/batch/delete/preview", routeimpact.Read},
		{"POST", "/api/v1/deployments/batch/start/preview", routeimpact.Read},
		{"POST", "/api/v1/deployments/batch/stop/preview", routeimpact.Read},
		{"POST", "/api/v1/deployments/batch/restart/preview", routeimpact.Read},
		{"POST", "/api/v1/deployments/batch/delete/preview", routeimpact.Read},
		{"POST", "/api/v1/deployments/batch/start", routeimpact.Reversible},
		{"POST", "/api/v1/deployments/batch/stop", routeimpact.Reversible},
		{"POST", "/api/v1/deployments/batch/restart", routeimpact.Reversible},
		{"POST", "/api/v1/models/batch/delete", routeimpact.Irreversible},
		{"POST", "/api/v1/deployments/batch/delete", routeimpact.Irreversible},
		{"POST", "/api/v1/deployments", routeimpact.Reversible},
		{"PUT", "/api/v1/deployments/{id}/replicas", routeimpact.Reversible},
		{"POST", "/api/v1/platform/tenants/{tenant_id}/deployments/{id}/force-stop", routeimpact.Forbidden},
		{"POST", "/api/v1/platform/tenants/{tenant_id}/deployments/{id}/resume-scheduling", routeimpact.Forbidden},
		{"DELETE", "/api/v1/deployments/{id}", routeimpact.Irreversible},
		{"POST", "/api/v1/providers/{id}/instances", routeimpact.Irreversible},
		{"PUT", "/api/v1/data-retention", routeimpact.Irreversible},
		{"PUT", "/api/v1/storages/{id}/files/upload", routeimpact.Irreversible},
		{"GET", "/api/v1/ssh-key", routeimpact.Forbidden},
		{"GET", "/api/v1/kube/clusters/{uuid}/manifest", routeimpact.Forbidden},
		{"PUT", "/api/v1/nodes/{uuid}/ssh", routeimpact.Forbidden},
		{"POST", "/api/v1/server/restart", routeimpact.Forbidden},
	} {
		if got := routeimpact.Classify(tc.method, tc.path); got != tc.want {
			t.Errorf("%s %s = %s, want %s", tc.method, tc.path, got, tc.want)
		}
	}
}
