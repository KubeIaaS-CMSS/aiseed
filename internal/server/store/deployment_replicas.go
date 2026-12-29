package store

import (
	"encoding/json"
	"errors"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/proto"
)

// replicaRemovedMessage is what an instance drained by a scale-down says.
const replicaRemovedMessage = "replica removed"

// ScaleDeploymentReplicas changes an ordinary deployment's replica count
// from the count the caller read to replicas and marks the instances the
// operator named as draining, in one transaction, so the controller never
// sees the new count with the named instances still filling it. Both parts
// are conditional: ErrStateChanged when the count or a named instance moved
// on since the caller read them (nothing is written). The events are
// published after the commit.
func (s *Store) ScaleDeploymentReplicas(id uint, from, replicas int, drain []string) error {
	var drained []Instance
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var dep Deployment
		if err := tx.First(&dep, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if dep.ExpansionBlocked && replicas > dep.Replicas {
			return ErrDeploymentExpansionBlocked
		}
		result := tx.Model(&Deployment{}).Where("id = ? AND replicas = ?", id, from).Update("replicas", replicas)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrStateChanged
		}
		dep.Replicas = replicas
		if err := reserveDeploymentQuotaTx(tx, &dep); err != nil {
			return err
		}
		var err error
		drained, err = transitionInstances(tx, id, drain, ReplicaFillingStates(), proto.InstDraining, replicaRemovedMessage)
		return err
	})
	if err != nil {
		return err
	}
	s.announceTransition(drained, proto.InstDraining, replicaRemovedMessage)
	s.Bus.PublishChange("deployment", uintKey(id), "replicas")
	return nil
}

// ReplicaUnitsPatch is what listing an ordinary multi-node deployment's
// replicas writes (planning.PlanReplicaUnits derives it from the list): the
// placement that lists them, the nodes they run on (the first replica's
// leader first), that leader, and the replica count.
type ReplicaUnitsPatch struct {
	Placement string
	NodeIDs   string
	NodeID    uint
	Replicas  int
}

// SetDeploymentReplicaUnits writes a multi-node deployment's listed replicas
// in one update. A stored master address belongs to the first replica's
// leader it was resolved for; when the list leads the first replica from
// another node it is cleared, so every replica rendezvous on its own leader.
// A replica left out of the list drains by the controller's hand.
func (s *Store) SetDeploymentReplicaUnits(id uint, patch ReplicaUnitsPatch) error {
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var dep Deployment
		if err := tx.Select("id", "node_id", "tenant_id", "n_nodes", "replicas", "expansion_blocked", "CPULimitMillis", "MemoryLimitBytes", "VRAMLimitBytes").First(&dep, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if dep.ExpansionBlocked && patch.Replicas > dep.Replicas {
			return ErrDeploymentExpansionBlocked
		}
		updates := map[string]any{"placement": patch.Placement, "node_ids": patch.NodeIDs, "node_id": patch.NodeID, "replicas": patch.Replicas}
		if dep.NodeID != patch.NodeID {
			updates["master_addr"] = ""
		}
		if err := tx.Model(&Deployment{}).Where("id = ?", id).Updates(updates).Error; err != nil {
			return err
		}
		dep.Replicas = patch.Replicas
		dep.NNodes = countReplicaNodes(patch.NodeIDs, patch.Replicas, dep.NNodes)
		if err := reserveDeploymentQuotaTx(tx, &dep); err != nil {
			return err
		}
		return nil
	})
	if err == nil {
		s.Bus.PublishChange("deployment", uintKey(id), "replicas")
	}
	return err
}

// countReplicaNodes keeps quota accounting aligned with the persisted
// multi-node placement. The node list is the authoritative list when it is a
// valid JSON array; otherwise retain the previous node count so a malformed
// placement cannot silently increase the quota footprint.
func countReplicaNodes(nodeIDs string, replicas, previous int) int {
	var ids []uint
	if err := json.Unmarshal([]byte(nodeIDs), &ids); err == nil && len(ids) > 0 {
		if replicas > 0 && len(ids)%replicas == 0 {
			return len(ids) / replicas
		}
		return len(ids)
	}
	return previous
}

// Count a distributed replica until the last rank and its file references
// have been removed. A rollout may temporarily have more attempts than were
// admitted; cleanup must never attempt to acquire additional quota.
func deploymentQuotaUnitsTx(tx *gorm.DB, d *Deployment) (int64, error) {
	desired := int64(max(1, d.Replicas))
	var held int64
	if err := tx.Model(&TenantQuotaReservation{}).Where("tenant_id = ? AND resource_type = ? AND resource_id = ? AND dimension = ? AND state <> ?", d.TenantID, "deployment", d.ID, QuotaInstances, QuotaReservationReleased).Select("COALESCE(MAX(amount),0)").Scan(&held).Error; err != nil {
		return 0, err
	}
	if held <= desired {
		return desired, nil
	}
	var occupied int64
	if err := tx.Model(&Instance{}).Where("deployment_id = ?", d.ID).Select("COUNT(DISTINCT CASE WHEN dist_group IS NULL OR dist_group = '' THEN 'i:' || uuid ELSE 'g:' || dist_group END)").Scan(&occupied).Error; err != nil {
		return 0, err
	}
	return max(desired, min(held, occupied)), nil
}

// Only revisit a deployment whose current reservation exceeds its target.
// Other instance deletions do not need to rewrite any usage.
func settleReplicaQuotaTx(tx *gorm.DB, id uint) error {
	if id == 0 {
		return nil
	}
	var dep Deployment
	err := tx.Model(&Deployment{}).Select("deployments.id", "deployments.tenant_id", "deployments.replicas", "deployments.n_nodes", "CPULimitMillis", "MemoryLimitBytes", "VRAMLimitBytes").
		Where("deployments.id = ? AND EXISTS (SELECT 1 FROM tenant_quota_reservations AS r WHERE r.resource_type = ? AND r.resource_id = deployments.id AND r.tenant_id = deployments.tenant_id AND r.dimension = ? AND r.state <> ? AND r.amount > deployments.replicas)", id, "deployment", QuotaInstances, QuotaReservationReleased).Take(&dep).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return reserveDeploymentQuotaTx(tx, &dep)
}
