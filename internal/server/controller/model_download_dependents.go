package controller

import (
	"sort"
	"sync"

	"aiseed.ai/aiseed/internal/server/planning"
	"aiseed.ai/aiseed/internal/server/store"
)

// A versioned reverse index keeps opaque launch documents in Go and avoids
// decoding the fleet for each canceled model/component. Deployment writes
// invalidate it through the store's existing event generation.
type downloadDependencyCache struct {
	mu         sync.Mutex
	generation uint64
	byModel    map[uint][]store.Deployment
	// undecodable are the active deployments whose models could not be read
	// from their launch documents, with the first such error.
	undecodable []uint
	// undecodableByTenant keeps malformed deployments within their tenant.
	undecodableByTenant map[uint]error
	undecodableTenant   map[uint]uint
}

// refresh rebuilds the index if a deployment changed since it was built.
// The caller holds cache.mu.
func (c *Controller) refreshDownloadUsers(cache *downloadDependencyCache) error {
	generation := c.store.Bus.Generation("deployment")
	if cache.byModel != nil && cache.generation == generation {
		return nil
	}
	deps, err := c.store.ListDeployments()
	if err != nil {
		return err
	}
	byModel := map[uint][]store.Deployment{}
	var undecodable []uint
	undecodableByTenant := map[uint]error{}
	undecodableTenant := map[uint]uint{}
	for _, dep := range deps {
		if dep.State != store.DeployActive {
			continue
		}
		ids, err := planning.DeploymentModelIDs(&dep)
		if err != nil {
			undecodable = append(undecodable, dep.ID)
			undecodableTenant[dep.ID] = dep.TenantID
			if _, ok := undecodableByTenant[dep.TenantID]; !ok {
				undecodableByTenant[dep.TenantID] = err
			}
			continue
		}
		for _, id := range ids {
			byModel[id] = append(byModel[id], dep)
		}
	}
	cache.byModel, cache.generation = byModel, generation
	cache.undecodable = undecodable
	cache.undecodableByTenant = undecodableByTenant
	cache.undecodableTenant = undecodableTenant
	return nil
}

// downloadDependents returns the active deployments that use any of the
// models. A deployment whose models cannot be read makes it fail: handing a
// download to a successor must not guess who else needs it.
func (c *Controller) downloadDependentsForTenant(modelIDs []uint, tenantID uint) ([]store.Deployment, error) {
	if tenantID == 0 {
		return nil, store.ErrTenantContextRequired
	}
	cache := &c.downloadUsers
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if err := c.refreshDownloadUsers(cache); err != nil {
		return nil, err
	}
	if err := cache.undecodableByTenant[tenantID]; err != nil {
		return nil, err
	}
	seen := map[uint]bool{}
	var out []store.Deployment
	for _, modelID := range modelIDs {
		for _, dep := range cache.byModel[modelID] {
			if dep.TenantID != tenantID {
				continue
			}
			if !seen[dep.ID] {
				seen[dep.ID] = true
				out = append(out, dep)
			}
		}
	}
	return out, nil
}

// downloadDependentIDsForTenant limits event-driven requeues to deployments
// owned by the model's tenant. A malformed deployment only broadens that same
// tenant's retry set; it cannot trigger another tenant's work.
func (c *Controller) downloadDependentIDsForTenant(modelIDs []uint, tenantID uint) ([]uint, error) {
	if tenantID == 0 {
		return nil, store.ErrTenantContextRequired
	}
	cache := &c.downloadUsers
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if err := c.refreshDownloadUsers(cache); err != nil {
		return nil, err
	}
	seen := map[uint]bool{}
	var out []uint
	for _, modelID := range modelIDs {
		for _, dep := range cache.byModel[modelID] {
			if dep.TenantID == tenantID {
				seen[dep.ID] = true
			}
		}
	}
	for _, depID := range cache.undecodable {
		if cache.undecodableTenant[depID] == tenantID {
			seen[depID] = true
		}
	}
	for depID := range seen {
		out = append(out, depID)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}
