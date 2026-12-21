package proxy

import (
	"context"

	"aiseed.ai/aiseed/internal/server/store"
)

// keyScopeKey carries a restricted API key's identity through a /v1 request,
// so every deployment selection on its path (first pick, wake hold, replay)
// stays inside the deployments the key may call.
type keyScopeKey struct{}

func withKeyScope(ctx context.Context, identity store.APIKeyIdentity) context.Context {
	if !identity.Restricted {
		return ctx
	}
	return context.WithValue(ctx, keyScopeKey{}, &identity)
}

// keyScopeFrom is the request's key scope; nil when it may call every
// deployment (an unrestricted key, the playground, or a request the gateway
// accepted without a key because an administrator opened it).
func keyScopeFrom(ctx context.Context) *store.APIKeyIdentity {
	identity, _ := ctx.Value(keyScopeKey{}).(*store.APIKeyIdentity)
	return identity
}

// selectForRequest selects a deployment instance within the request's key
// scope, leased for the request's class (admissionFrom), and refuses it when
// busy if it asked to be (busyDeclared).
func (p *Proxy) selectForRequest(ctx context.Context, modelName, affinity string) (*store.Deployment, target, *refusal, bool) {
	adm := admissionFrom(ctx)
	adm.rejectBusy = busyDeclared(ctx)
	if id, ok := deploymentIDFrom(ctx); ok {
		return p.selectFixedDeployment(ctx, id, modelName, affinity, adm)
	}
	return p.selectScopedDeploymentInstance(keyScopeFrom(ctx), modelName, affinity, adm)
}

// selectFixedDeployment routes an internal caller to the deployment saved in
// its configuration. It deliberately does not fall back to another deployment
// serving the same name; a changed or unavailable saved target is surfaced to
// the caller and the assistant can ask the user to choose again.
func (p *Proxy) selectFixedDeployment(ctx context.Context, id uint, modelName, affinity string, adm admission) (*store.Deployment, target, *refusal, bool) {
	if scope := keyScopeFrom(ctx); scope != nil && !scope.Allows(id) {
		return nil, target{}, refuse(ErrorModelAccessDenied, map[string]any{"model": modelName}), false
	}
	dep, err := p.store.GetDeployment(id)
	if err != nil || dep == nil || dep.ServedName != modelName || dep.State != store.DeployActive {
		return dep, target{}, refuse(ErrorModelNotFound, map[string]any{"model": modelName}), false
	}
	tgt, rejection, asleep := p.selectDeploymentInstances(dep, modelName, affinity, adm)
	if rejection != nil {
		return dep, target{}, rejection, asleep
	}
	return dep, tgt, nil, false
}
