package store

import (
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// ---- deployments ----

const (
	instanceEventCreated       = "INSTANCE_CREATED"
	instanceEventStateChanged  = "INSTANCE_STATE_CHANGED"
	instanceEventStatusUpdated = "INSTANCE_STATUS_UPDATED"
	instanceEventSleepResult   = "INSTANCE_SLEEP_RESULT"
	instanceEventRemoved       = "INSTANCE_REMOVED"
)

// CreateDeployment persists a new deployment (desired state) that states no
// node requirements.
func (s *Store) CreateDeployment(d *Deployment) (*Deployment, error) {
	return s.CreateDeploymentWithRequirements(d, nil)
}

// GetDeployment loads a deployment by id.
func (s *Store) GetDeployment(id uint) (*Deployment, error) {
	var d Deployment
	if err := s.db.First(&d, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &d, nil
}

// GetDeploymentForTenant reads a deployment only inside the active tenant.
func (s *Store) GetDeploymentForTenant(id, tenantID uint) (*Deployment, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var d Deployment
	if err := s.db.Where("id = ? AND tenant_id = ?", id, tenantID).First(&d).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &d, nil
}

// ListDeployments returns all deployments newest-first. The two JSON blobs
// only the edit and launch paths read are left to those single-row paths:
// the list DTO and scheduling need neither, and the snapshot rebuilds often.
func (s *Store) ListDeployments() ([]Deployment, error) {
	var ds []Deployment
	err := s.reader().Omit("env", "container_overrides").Order("id desc").Find(&ds).Error
	return ds, err
}

// ListDeploymentsForTenant returns newest-first deployments owned by one
// tenant. The unscoped method remains for platform controllers and fixtures.
func (s *Store) ListDeploymentsForTenant(tenantID uint) ([]Deployment, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var ds []Deployment
	err := s.reader().Where("tenant_id = ?", tenantID).Omit("env", "container_overrides").Order("id desc").Find(&ds).Error
	return ds, err
}

// DeploymentByServedName finds the newest active deployment by its served
// model name. Callers that need to route traffic across overlapping rollout
// attempts must use DeploymentsByServedName and select a ready instance.
func (s *Store) DeploymentByServedName(name string) (*Deployment, error) {
	var d Deployment
	err := s.db.Where("served_name = ? AND desired_state = ?", name, "active").Order("id desc").First(&d).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &d, err
}

// DeploymentsByServedName returns active rollout candidates newest-first. A
// served name is intentionally not a database unique key: a replacement may
// be starting while the previous deployment is still serving traffic.
func (s *Store) DeploymentsByServedName(name string) ([]Deployment, error) {
	var deployments []Deployment
	err := s.db.Where("served_name = ? AND desired_state = ?", name, "active").Order("id desc").Find(&deployments).Error
	return deployments, err
}

// DeploymentsByServedNameForTenant returns only active candidates in one
// tenant, allowing identical served names in separate tenants.
func (s *Store) DeploymentsByServedNameForTenant(name string, tenantID uint) ([]Deployment, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var deployments []Deployment
	err := s.db.Where("served_name = ? AND desired_state = ? AND tenant_id = ?", name, "active", tenantID).Order("id desc").Find(&deployments).Error
	return deployments, err
}

func (s *Store) SetDeploymentRoutingPolicy(id uint, policy string) error {
	err := s.db.Model(&Deployment{}).Where("id = ?", id).Update("routing_policy", policy).Error
	if err == nil {
		s.Bus.PublishChange("deployment", uintKey(id), "routing")
	}
	return err
}

// A deployment's health check threshold: how long a check waits for its
// reply, in seconds.
const (
	HealthCheckThresholdSecLo      = 1
	HealthCheckThresholdSecHi      = 600
	DefaultHealthCheckThresholdSec = 60
)

// ValidHealthCheckThresholdSec reports whether seconds is a threshold a
// deployment may state.
func ValidHealthCheckThresholdSec(seconds int) bool {
	return seconds >= HealthCheckThresholdSecLo && seconds <= HealthCheckThresholdSecHi
}

// SetDeploymentHealthCheck turns a deployment's health check on or off and
// sets how long a check waits.
func (s *Store) SetDeploymentHealthCheck(id uint, enabled bool, thresholdSec int) error {
	err := s.db.Model(&Deployment{}).Where("id = ?", id).Updates(map[string]any{"health_check": enabled, "health_check_threshold_sec": thresholdSec}).Error
	if err == nil {
		s.Bus.PublishChange("deployment", uintKey(id), "health_check")
	}
	return err
}

// SetDeploymentTokenize opens or closes the gateway's tokenize routes for a
// deployment. The change reaches the gateway's route table through the
// published change; nothing restarts.
func (s *Store) SetDeploymentTokenize(id uint, enabled bool) error {
	err := s.db.Model(&Deployment{}).Where("id = ?", id).Update("tokenize_disabled", !enabled).Error
	if err == nil {
		s.Bus.PublishChange("deployment", uintKey(id), "tokenize")
	}
	return err
}

// HealthCheckedDeployments are the deployments with the health check on,
// with the columns a check needs.
func (s *Store) HealthCheckedDeployments() ([]Deployment, error) {
	var out []Deployment
	err := s.db.Select("id", "model_id", "served_name", "desired_state", "health_check", "health_check_threshold_sec").
		Where("health_check = ?", true).Order("id").Find(&out).Error
	return out, err
}

// SetDeploymentPlacement replaces a deployment's placement and node list,
// the two columns a PD deployment's per-role scaling changes (ADR 0028).
func (s *Store) SetDeploymentPlacement(id uint, placement, nodeIDs string, nodeID uint) error {
	err := s.db.Model(&Deployment{}).Where("id = ?", id).Updates(map[string]any{"placement": placement, "node_ids": nodeIDs, "node_id": nodeID}).Error
	if err == nil {
		s.Bus.PublishChange("deployment", uintKey(id), "placement")
	}
	return err
}

// UpdateInstanceDesiredState replaces the serialized desired state for an
// instance. The physical column keeps its historical name; callers only use
// the domain name and never treat it as another kind of Spec. The event tells
// the route table to refresh because desired state carries serving identity
// and eligibility fields used by the proxy candidate snapshot.
func (s *Store) UpdateInstanceDesiredState(uuid, desiredStateJSON string) error {
	err := s.db.Model(&Instance{}).Where("uuid = ?", uuid).Update("spec", desiredStateJSON).Error
	if err == nil {
		s.Bus.PublishChange("instance", uuid, "desired-state")
	}
	return err
}

// SetDeploymentState flips active/stopped/deleting. Taking the typed state
// keeps new string literals from reaching the column. Leaving active ends a
// rolling restart in progress: its instances are removed anyway. A deletion
// cannot be withdrawn by a later state write (ErrStateChanged).
func (s *Store) SetDeploymentState(id uint, state DeploymentState) error {
	if state == DeployActive {
		var blocked bool
		if err := s.db.Model(&Deployment{}).Where("id = ?", id).Select("expansion_blocked").Scan(&blocked).Error; err != nil {
			return err
		}
		if blocked {
			return ErrDeploymentExpansionBlocked
		}
	}
	updates := map[string]any{"desired_state": string(state)}
	if state != DeployActive {
		updates["restart_requested_at"] = nil
	}
	query := s.db.Model(&Deployment{}).Where("id = ?", id)
	if state != DeployDeleting {
		query = query.Where("desired_state <> ?", string(DeployDeleting))
	}
	result := query.Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		if _, err := s.GetDeployment(id); err != nil {
			return err
		}
		return ErrStateChanged
	}
	s.Bus.PublishChange("deployment", uintKey(id), "state:"+string(state))
	return nil
}

// ForceStopDeploymentForTenant is the platform-only stop path used after a
// revoked grant has drained a deployment. It changes only the desired state;
// the controller still performs the asynchronous instance teardown.
func (s *Store) ForceStopDeploymentForTenant(tenantID, id uint) error {
	if tenantID == 0 {
		return ErrTenantContextRequired
	}
	result := s.db.Model(&Deployment{}).Where("id = ? AND tenant_id = ? AND desired_state <> ?", id, tenantID, DeployDeleting).
		Updates(map[string]any{"desired_state": string(DeployStopped), "restart_requested_at": nil, "updated_at": time.Now().UTC()})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		if _, err := s.GetDeploymentForTenant(id, tenantID); err != nil {
			return err
		}
		return ErrStateChanged
	}
	s.Bus.PublishChange("deployment", uintKey(id), "state:"+string(DeployStopped))
	return nil
}

// DeleteDeployment removes a deployment after its instances have been torn
// down by the controller. Instance events are deployment-owned history and are
// removed together with the deployment; its names stay behind in
// DeletedDeployment for the usage and statistics it leaves.
func (s *Store) DeleteDeployment(id uint) error {
	_, err := s.deleteDeployment(id, 0)
	return err
}

// ForceDeleteDeploymentForTenant returns the agent identities of the instances
// removed by the committed transaction. The deployment's ownership, not the
// tenant's current grants on those nodes, authorizes this internal cleanup.
func (s *Store) ForceDeleteDeploymentForTenant(id, tenantID uint) ([]string, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	return s.deleteDeployment(id, tenantID)
}

func (s *Store) deleteDeployment(id, tenantID uint) ([]string, error) {
	var deletedInstances, scopedKeys []string
	var cleanupNodes []string
	var removals []InstanceEvent
	var deletedTenantID uint
	auditChainMu.Lock()
	defer auditChainMu.Unlock()
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var dep Deployment
		query := tx.Select("id", "tenant_id", "name", "served_name")
		if tenantID != 0 {
			query = query.Where("tenant_id = ?", tenantID)
		}
		if err := query.First(&dep, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		deletedTenantID = dep.TenantID
		var insts []Instance
		if err := tx.Where("deployment_id = ?", id).Find(&insts).Error; err != nil {
			return err
		}
		if tenantID != 0 && len(insts) != 0 {
			if err := tx.Table("instances AS i").Joins("JOIN nodes AS n ON n.id = i.node_id").
				Where("i.deployment_id = ? AND n.uuid <> ''", id).
				Distinct("n.uuid").Order("n.uuid").Pluck("n.uuid", &cleanupNodes).Error; err != nil {
				return err
			}
		}
		for _, inst := range insts {
			deletedInstances = append(deletedInstances, inst.UUID)
			removed, err := deleteInstanceRecords(tx, &inst)
			if err != nil {
				return err
			}
			removals = append(removals, removed...)
		}
		var err error
		scopedKeys, err = deleteDeploymentRecordsTx(tx, &dep)
		if err != nil {
			return err
		}
		return appendAuditEventTx(tx, &AuditEvent{TenantID: deletedTenantID, ActorTenantID: deletedTenantID, Action: "deployment.delete", ResourceType: "deployment", ResourceID: fmt.Sprint(id), ResultCode: "OK"})
	})
	if err != nil {
		return nil, err
	}
	s.publishDeletedDeployments([]uint{id}, scopedKeys)
	for _, ev := range removals {
		s.observe(ev, nil)
	}
	for _, uuid := range deletedInstances {
		s.Bus.PublishChange("instance", uuid, "deleted")
	}
	return cleanupNodes, nil
}

// UpdateDeploymentLaunchConfig rewrites the three columns that together are a
// deployment's launch configuration: the complete typed configuration, the
// user's residual arguments, and the catalog selection snapshot whose own
// arguments are the template's residual. They are written in one transaction
// because a row holding a new configuration next to an old snapshot would
// describe a launch nothing produced.
//
// The values are computed by the deploy package; store deliberately knows only
// that these three columns move together.
func (s *Store) UpdateDeploymentLaunchConfig(id uint, quickParamsJSON, extraArgs, snapshotJSON string) error {
	err := s.db.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&Deployment{}).Where("id = ?", id).Updates(map[string]any{
			"quick_params": quickParamsJSON,
			"extra_args":   extraArgs,
			// The snapshot's physical column keeps its historical name.
			"template_snapshot": snapshotJSON,
		})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrNotFound
		}
		return nil
	})
	if err == nil {
		s.Bus.PublishChange("deployment", uintKey(id), "launch_config")
	}
	return err
}
