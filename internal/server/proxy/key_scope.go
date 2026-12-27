package proxy

import (
	"context"
	"errors"

	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/server/uxrecord"
)

// keyScopeKey carries a restricted API key's identity through a /v1 request,
// so every deployment selection on its path (first pick, wake hold, replay)
// stays inside the deployments the key may call.
type keyScopeKey struct{}

func withKeyScope(ctx context.Context, identity store.APIKeyIdentity) context.Context {
	if identity.TenantID == 0 && !identity.Restricted {
		return ctx
	}
	return context.WithValue(ctx, keyScopeKey{}, &identity)
}

// withCallerScope carries the active tenant for server-owned requests that do
// not have an API key (console batch work, Playground, and AI). API keys use
// their stored identity instead, so a stale caller field cannot widen access.
func withCallerScope(ctx context.Context, caller uxrecord.Caller) context.Context {
	if caller.TenantID == 0 {
		return ctx
	}
	return withKeyScope(ctx, store.APIKeyIdentity{TenantID: caller.TenantID})
}

// keyScopeFrom is the request's key scope; nil when it may call every
// deployment (an unrestricted key, the playground, or a request the gateway
// accepted without a key because an administrator opened it).
func keyScopeFrom(ctx context.Context) *store.APIKeyIdentity {
	identity, _ := ctx.Value(keyScopeKey{}).(*store.APIKeyIdentity)
	return identity
}

func (p *Proxy) deploymentForScope(scope *store.APIKeyIdentity, id uint) (*store.Deployment, error) {
	if scope != nil && scope.TenantID != 0 {
		return p.store.GetDeploymentForTenant(id, scope.TenantID)
	}
	return p.store.GetDeployment(id)
}

func (p *Proxy) instancesForDeployment(dep *store.Deployment) ([]store.Instance, error) {
	if dep == nil {
		return nil, store.ErrNotFound
	}
	if dep.TenantID != 0 {
		return p.store.InstancesForDeploymentForTenant(dep.ID, dep.TenantID)
	}
	return p.store.InstancesForDeployment(dep.ID)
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
	scope := keyScopeFrom(ctx)
	dep, err := p.deploymentForScope(scope, id)
	if errors.Is(err, store.ErrNotFound) && scope != nil && scope.TenantID != 0 {
		if foreign, foreignErr := p.store.GetDeployment(id); foreignErr == nil && foreign.TenantID != scope.TenantID {
			return nil, target{}, refuse(ErrorModelAccessDenied, map[string]any{"model": modelName}), false
		}
	}
	if err != nil || dep == nil || dep.ServedName != modelName || dep.State != store.DeployActive {
		return dep, target{}, refuse(ErrorModelNotFound, map[string]any{"model": modelName}), false
	}
	if scope != nil && !scope.AllowsDeployment(dep) {
		return dep, target{}, refuse(ErrorModelAccessDenied, map[string]any{"model": modelName}), false
	}
	tgt, rejection, asleep := p.selectDeploymentInstances(dep, modelName, affinity, adm)
	if rejection != nil {
		return dep, target{}, rejection, asleep
	}
	return dep, tgt, nil, false
}
