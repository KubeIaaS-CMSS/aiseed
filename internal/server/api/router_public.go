package api

import (
	"github.com/go-chi/chi/v5"

	"aiseed.ai/aiseed/internal/server/inferenceapi"
)

// registerPublicRoutes mounts endpoints that do not belong to the management
// route tree. Keeping these routes separate makes the top-level router easier
// to audit without changing their authentication or ordering semantics.
func registerPublicRoutes(r chi.Router, a *apiHandlers, d Deps) {
	// Agent long-connection endpoint (WS upgrade → yamux). Authentication is
	// performed by the hub's per-node-token handshake, not management JWT.
	r.Get("/api/v1/agent/connect", d.AgentConnect)

	// Install script (curl | sh, with an explicit per-node token).
	if d.InstallSh != nil {
		r.Get("/install.sh", d.InstallSh)
	}

	// Kubernetes manifest, fetched by `kubectl apply -f` with the cluster's
	// enrollment token in place of a login.
	r.Get("/kube/manifest.yaml", a.kubeManifestByToken)
	// The check after an apply, fetched by `curl … | bash` the same way.
	r.Get("/kube/check.sh", a.kubeCheckByToken)

	// Slurm health-check scripts, fetched by `curl … | sudo sh` and by the
	// controller's setup, with the cluster's enrollment token in place of a login.
	r.Get("/slurm/setup.sh", a.slurmSetupByToken)
	r.Get("/slurm/check.sh", a.slurmCheckByToken)
	r.Get("/slurm/token-status", a.slurmTokenStatus)

	// Data plane: OpenAI-compatible /v1. ProxyV1 owns API-key auth for every
	// endpoint, including /v1/models and the batch files.
	if d.ProxyV1 != nil {
		r.Handle("/v1/*", d.ProxyV1)
		r.Handle(inferenceapi.ServePrefix+"*", d.ProxyV1)
	}
}
