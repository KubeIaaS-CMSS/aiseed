package store

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/auth"
	"gorm.io/gorm"
)

const GrantDrainMessage = "resource grant revoked"

type grantDrainChanges struct {
	deployments []uint
	instances   []Instance
	removing    []Instance
}

type grantDrainGeneration struct {
	deployment uint
	group      string
	attempt    int
}

func grantGeneration(in Instance) grantDrainGeneration {
	return grantDrainGeneration{in.DeploymentID, in.DistGroup, in.DistAttempt}
}

// A stored hardware identity takes precedence over device indexes, which can
// change when a card disappears. A missing binding on an older instance is
// treated conservatively when we cannot establish which card it used.
func instanceUsesRevokedCard(in Instance, card GPU) bool {
	var idents []string
	if card.Ident != "" && !strings.HasPrefix(card.Ident, "index:") && json.Unmarshal([]byte(in.GPUIdents), &idents) == nil && len(idents) != 0 && !slices.Contains(idents, "") {
		return slices.Contains(idents, card.Ident)
	}
	var indexes []int
	if card.Index >= 0 && json.Unmarshal([]byte(in.GPUIndexes), &indexes) == nil && indexes != nil {
		return slices.Contains(indexes, card.Index)
	}
	return true
}

func grantDrainDeployments(tx *gorm.DB, tenantID uint) *gorm.DB {
	return tx.Model(&Deployment{}).Where("tenant_id = ? AND desired_state <> ?", tenantID, DeployDeleting)
}

func planGrantDrain(tx *gorm.DB, tenantID uint, kind string, id uint) (grantDrainChanges, []Instance, error) {
	var change grantDrainChanges
	nodeID := id
	var card GPU
	switch kind {
	case ResourceTypeNode:
	case ResourceTypeGPU:
		if err := tx.Select("id", "node_id", "ident", "index").First(&card, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return change, nil, nil
			}
			return change, nil, err
		}
		nodeID = card.NodeID
	default:
		return change, nil, nil
	}
	tenantDeployments := func() *gorm.DB {
		return grantDrainDeployments(tx, tenantID)
	}
	var local []Instance
	if err := tx.Where("node_id = ? AND deployment_id IN (?) AND state <> ?", nodeID, tenantDeployments().Select("id"), proto.InstStopped).
		Select("id", "uuid", "deployment_id", "state", "dist_group", "dist_attempt", "gpu_idents", "gp_uindexes").Find(&local).Error; err != nil {
		return change, nil, err
	}
	deployments := make(map[uint]bool)
	instances := make(map[uint]Instance)
	groups := make(map[grantDrainGeneration]bool)
	for _, in := range local {
		if kind == ResourceTypeGPU && !instanceUsesRevokedCard(in, card) {
			continue
		}
		deployments[in.DeploymentID] = true
		instances[in.ID] = in
		if in.DistGroup != "" {
			groups[grantGeneration(in)] = true
		}
	}
	if kind == ResourceTypeNode {
		var pinned []uint
		if err := tenantDeployments().Where("node_id = ?", nodeID).Pluck("id", &pinned).Error; err != nil {
			return change, nil, err
		}
		for _, id := range pinned {
			deployments[id] = true
		}
	}
	for id := range deployments {
		change.deployments = append(change.deployments, id)
	}
	if len(change.deployments) == 0 {
		return change, nil, nil
	}
	if len(groups) != 0 {
		var peers []Instance
		if err := tx.Where("deployment_id IN ? AND dist_group <> '' AND state <> ?", change.deployments, proto.InstStopped).
			Select("id", "uuid", "deployment_id", "state", "dist_group", "dist_attempt").Find(&peers).Error; err != nil {
			return change, nil, err
		}
		for _, in := range peers {
			if groups[grantGeneration(in)] {
				instances[in.ID] = in
			}
		}
	}
	selected := make([]Instance, 0, len(instances))
	for _, in := range instances {
		selected = append(selected, in)
	}
	return change, selected, nil
}

func markGrantDrainTx(tx *gorm.DB, tenantID uint, kind string, id uint, now time.Time) (grantDrainChanges, error) {
	change, instances, err := planGrantDrain(tx, tenantID, kind, id)
	if err != nil || len(change.deployments) == 0 {
		return change, err
	}
	if err := grantDrainDeployments(tx, tenantID).Where("id IN ?", change.deployments).Updates(map[string]any{
		"expansion_blocked": true, "expansion_block_reason": GrantDrainMessage, "restart_requested_at": nil, "updated_at": now,
	}).Error; err != nil {
		return change, err
	}
	var selected, draining, removing []uint
	for _, in := range instances {
		selected = append(selected, in.ID)
		switch {
		case in.State == proto.InstRunning || in.State == proto.InstDraining:
			draining = append(draining, in.ID)
			change.instances = append(change.instances, in)
		case proto.InstanceFillsReplica(in.State):
			// A replica that has not served must not start on reconnect.
			removing = append(removing, in.ID)
			change.removing = append(change.removing, in)
		}
	}
	if len(selected) != 0 {
		if err := tx.Model(&Instance{}).Where("id IN ? AND grant_drain_started_at IS NULL", selected).
			Update("grant_drain_started_at", now).Error; err != nil {
			return change, err
		}
	}
	if len(draining) != 0 {
		if err := tx.Model(&Instance{}).Where("id IN ?", draining).Updates(map[string]any{
			"state": proto.InstDraining, "message": GrantDrainMessage, "runtime_failure": "",
		}).Error; err != nil {
			return change, err
		}
	}
	if len(removing) != 0 {
		if err := tx.Model(&Instance{}).Where("id IN ?", removing).Updates(map[string]any{
			"state": proto.InstRemoving, "message": GrantDrainMessage, "runtime_failure": "",
		}).Error; err != nil {
			return change, err
		}
	}
	return change, nil
}

type GrantRevocationImpact struct {
	Deployments []Deployment
	Instances   int
}

// PreviewTenantGrantRevocation uses the same selection as the transactional
// revoke. The preview is a snapshot; revoke always checks the live placement.
func (s *Store) PreviewTenantGrantRevocation(p auth.Principal, kind string, id uint) (GrantRevocationImpact, error) {
	var out GrantRevocationImpact
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := (&tenantGrantActor{principal: p}).recheck(tx, p.TenantID); err != nil {
			return err
		}
		var grant TenantResourceGrant
		err := tx.Select("id").Where("tenant_id = ? AND resource_type = ? AND resource_id = ? AND status = ?",
			p.TenantID, kind, id, GrantStatusActive).Take(&grant).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrGrantNotFound
		}
		if err != nil {
			return err
		}
		change, instances, err := planGrantDrain(tx, p.TenantID, kind, id)
		if err != nil || len(change.deployments) == 0 {
			return err
		}
		out.Instances = len(instances)
		return grantDrainDeployments(tx, p.TenantID).Where("id IN ?", change.deployments).
			Select("id", "name").Order("id").Find(&out.Deployments).Error
	})
	return out, err
}
