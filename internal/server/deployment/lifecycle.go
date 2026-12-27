package deployment

import (
	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/internal/server/resourcebatch"
	"aiseed.ai/aiseed/internal/server/store"
	"context"
	"errors"
	"time"
)

const (
	ActionStart    = "start"
	ActionStop     = "stop"
	ActionRestart  = "restart"
	ActionDelete   = "delete"
	RestartRolling = "rolling"
	RestartAll     = "all"
)

// LifecycleResult includes the operator event to record after a successful
// request. The transport adds the authenticated operator's identity.
type LifecycleResult struct {
	Deployment  *store.Deployment
	EventCode   string
	EventParams map[string]any
}

func RestartStrategy(strategy string) (string, error) {
	if strategy == "" {
		return RestartRolling, nil
	}
	if strategy != RestartRolling && strategy != RestartAll {
		return "", invalid(productError(messages.ErrorRestartStrategyInvalid, "strategy must be rolling or all", map[string]any{"strategy": strategy}))
	}
	return strategy, nil
}

func (s *Service) deploymentForTenant(ctx context.Context, id uint) (*store.Deployment, error) {
	tenantID := s.tenantID(ctx)
	if tenantID == 0 {
		return nil, store.ErrTenantContextRequired
	}
	return s.d.Store.GetDeploymentForTenant(id, tenantID)
}

// CheckLifecycle applies the same tenant scope and preconditions used by
// Lifecycle. Preview is advisory: every write repeats the state check,
// including the store's guard.
func (s *Service) CheckLifecycle(ctx context.Context, id uint, action string) (*store.Deployment, error) {
	dep, err := s.deploymentForTenant(ctx, id)
	if err != nil {
		return nil, err
	}
	if action == ActionRestart {
		if dep.State != store.DeployActive {
			return dep, conflict(productError(messages.ErrorDeploymentNotActive, "only an active deployment can be restarted", map[string]any{"state": string(dep.State)}))
		}
		if err := s.CheckRestartStorage(dep); err != nil {
			return dep, conflict(err)
		}
	} else if (action == ActionStart || action == ActionStop) && dep.State == store.DeployDeleting {
		return dep, conflict(productError(messages.ErrorDeploymentDeleting, "the deployment is being deleted", nil))
	}
	return dep, nil
}

// Lifecycle is the single and batch start/stop/restart/ordinary-delete use
// case. Force deletion is deliberately outside this surface.
func (s *Service) Lifecycle(ctx context.Context, id uint, action, strategy string) (*LifecycleResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if action != ActionStart && action != ActionStop && action != ActionRestart && action != ActionDelete {
		return nil, invalid(productError(messages.ErrorFieldInvalid, "unknown deployment action", map[string]any{"field": "action"}))
	}
	if action == ActionRestart {
		var err error
		strategy, err = RestartStrategy(strategy)
		if err != nil {
			return nil, err
		}
	}
	dep, err := s.CheckLifecycle(ctx, id, action)
	if err != nil {
		return nil, err
	}
	result := &LifecycleResult{}
	switch action {
	case ActionStart:
		var state store.DeploymentState
		state, err = s.d.Store.StartDeployment(id)
		if err == nil && state == store.DeployDeleting {
			err = conflict(productError(messages.ErrorDeploymentDeleting, "the deployment is being deleted", nil))
		}
	case ActionStop:
		err = s.d.Store.SetDeploymentState(id, store.DeployStopped)
		if errors.Is(err, store.ErrStateChanged) {
			err = conflict(productError(messages.ErrorDeploymentDeleting, "the deployment is being deleted", nil))
		}
	case ActionDelete:
		if dep.State != store.DeployDeleting {
			err = s.d.Store.SetDeploymentState(id, store.DeployDeleting)
		}
	case ActionRestart:
		if strategy == RestartRolling {
			insts, e := s.d.Store.InstancesForDeploymentForTenant(id, dep.TenantID)
			if e != nil {
				return nil, e
			}
			view, e := NewReplicaView(NewStoreRowsWithConnections(s.d.Store, nil, s.d.Online), dep, insts)
			if e != nil {
				return nil, e
			}
			err = s.d.Store.RequestRollingRestart(id, time.Now().UTC())
			result.EventCode = store.EventDeploymentRollingRestarted
			result.EventParams = map[string]any{"replicas": len(view.Match.Slots)}
		} else {
			var restarted int
			restarted, err = s.d.Store.RestartDeploymentNow(id)
			result.EventCode = store.EventDeploymentRestarted
			result.EventParams = map[string]any{"instances": restarted}
		}
		if errors.Is(err, store.ErrStateChanged) {
			current := dep.State
			if fresh, e := s.d.Store.GetDeploymentForTenant(id, dep.TenantID); e == nil {
				current = fresh.State
			}
			err = conflict(productError(messages.ErrorDeploymentNotActive, "only an active deployment can be restarted", map[string]any{"state": string(current)}))
		}
	}
	if err != nil {
		return nil, err
	}
	if action == ActionDelete {
		// The state write is the acceptance boundary. The controller may have
		// completed deletion already; absence after commit is success too.
		dep.State = store.DeployDeleting
		result.Deployment = dep
		return result, nil
	}
	result.Deployment, err = s.d.Store.GetDeploymentForTenant(id, dep.TenantID)
	return result, err
}

// BatchLifecycle uses a single bounded selection and never starts background
// workers. The callback records the same operator event as a single request.
func (s *Service) BatchLifecycle(ctx context.Context, ids []uint, action, strategy string, record func(uint, *LifecycleResult)) ([]resourcebatch.Outcome, error) {
	ids, err := resourcebatch.IDs(ids)
	if err != nil {
		return nil, invalid(err)
	}
	if action == ActionRestart {
		strategy, err = RestartStrategy(strategy)
		if err != nil {
			return nil, err
		}
	}
	return resourcebatch.Run(ctx, ids, func(id uint) error {
		result, err := s.Lifecycle(ctx, id, action, strategy)
		if err == nil && record != nil {
			record(id, result)
		}
		return err
	}), nil
}

// checkRestartStorage uses the launch source rule: a serving process may keep
// its weights in memory while storage is unavailable, but its replacement cannot.
func (s *Service) CheckRestartStorage(dep *store.Deployment) error {
	if dep.ModelID == 0 {
		return nil
	}
	if dep.TenantID == 0 {
		return store.ErrTenantContextRequired
	}
	insts, err := s.d.Store.InstancesForDeploymentForTenant(dep.ID, dep.TenantID)
	if err != nil {
		return err
	}
	rules, err := s.d.Store.SourceRulesFor(dep)
	if err != nil {
		return err
	}
	checked := map[uint]bool{}
	for _, inst := range insts {
		if checked[inst.NodeID] {
			continue
		}
		checked[inst.NodeID] = true
		node, err := s.d.Store.NodeByID(inst.NodeID)
		if err != nil {
			continue
		}
		src, err := s.d.Store.ModelSourceOn(dep.ModelID, node, rules)
		if err != nil {
			return err
		}
		if src.Action != store.SourceRefused {
			continue
		}
		storage, why := src.Location.Storage.Name, src.Reason
		if state := src.Location.NodeState; state != nil {
			why = state.State
		}
		name := nodeDisplayName(node)
		return productError(messages.ErrorStorageUnavailableOnNode, "the storage "+storage+" is not ready on "+name+" ("+why+"); a restarted instance could not load the model", map[string]any{"storage": storage, "node": name, "state": why})
	}
	return nil
}
