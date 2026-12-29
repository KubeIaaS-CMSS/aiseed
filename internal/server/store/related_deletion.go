package store

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/nodelabel"
)

// RelatedDeletionLimit bounds one explicitly confirmed deletion.
const RelatedDeletionLimit = 100

// RelatedDeploymentDeletion is a read-time fact, never persisted. Any instance
// row keeps its deployment, including stopped and pending-removal instances.
type RelatedDeploymentDeletion struct {
	ID            uint
	Name          string
	State         DeploymentState
	InstanceCount int64
	CanDelete     bool
}

func (s *Store) ModelDeletionPlan(id uint) ([]RelatedDeploymentDeletion, error) {
	return s.modelDeletionPlan(id, 0)
}

// ModelDeletionPlanForTenant limits the preview to deployments owned by the
// selected tenant. The model itself must also belong to that tenant.
func (s *Store) ModelDeletionPlanForTenant(id, tenantID uint) ([]RelatedDeploymentDeletion, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	return s.modelDeletionPlan(id, tenantID)
}

func (s *Store) modelDeletionPlan(id, tenantID uint) ([]RelatedDeploymentDeletion, error) {
	var out []RelatedDeploymentDeletion
	err := s.db.Transaction(func(tx *gorm.DB) error {
		modelQuery := tx.Select("id").Where("id = ?", id)
		if tenantID != 0 {
			modelQuery = modelQuery.Where("tenant_id = ?", tenantID)
		}
		if err := modelQuery.First(&Model{}).Error; err != nil {
			return missingRow(err)
		}
		var deps []Deployment
		depQuery := tx.Select("id", "name", "desired_state").Where("model_id = ?", id)
		if tenantID != 0 {
			depQuery = depQuery.Where("tenant_id = ?", tenantID)
		}
		if err := depQuery.Order("id").Find(&deps).Error; err != nil {
			return err
		}
		var err error
		out, err = relatedDeletionRows(tx, deps)
		return err
	})
	return out, err
}

// NodeDeletionPlanForTenant exposes only the tenant's own deployment rows,
// even when more than one tenant has a grant for the node.
func (s *Store) NodeDeletionPlanForTenant(uuid string, tenantID uint) ([]RelatedDeploymentDeletion, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var out []RelatedDeploymentDeletion
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var node Node
		if err := tx.Select("id", "uuid").Where("uuid = ?", uuid).First(&node).Error; err != nil {
			return missingRow(err)
		}
		deps, err := nodeRelatedDeployments(tx, &node, tenantID)
		if err != nil {
			return err
		}
		out, err = relatedDeletionRows(tx, deps)
		return err
	})
	return out, err
}

func missingRow(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	return err
}

func relatedDeletionRows(tx *gorm.DB, deps []Deployment) ([]RelatedDeploymentDeletion, error) {
	out := make([]RelatedDeploymentDeletion, 0, len(deps))
	if len(deps) == 0 {
		return out, nil
	}
	ids := make([]uint, 0, len(deps))
	for _, dep := range deps {
		ids = append(ids, dep.ID)
	}
	var counts []struct {
		DeploymentID uint
		N            int64
	}
	if err := tx.Model(&Instance{}).Select("deployment_id, count(*) AS n").Where("deployment_id IN ?", ids).Group("deployment_id").Scan(&counts).Error; err != nil {
		return nil, err
	}
	byID := map[uint]int64{}
	for _, row := range counts {
		byID[row.DeploymentID] = row.N
	}
	for _, dep := range deps {
		out = append(out, RelatedDeploymentDeletion{ID: dep.ID, Name: dep.Name, State: dep.State, InstanceCount: byID[dep.ID], CanDelete: dep.State == DeployStopped && byID[dep.ID] == 0})
	}
	return out, nil
}

// nodeRelatedDeployments asks indexed explicit references first. Only legacy
// multi-node lists need decoding; malformed lists fail closed during deletion.
func nodeRelatedDeployments(tx *gorm.DB, node *Node, tenantID uint) ([]Deployment, error) {
	var deps []Deployment
	if err := tx.Select("id", "name", "desired_state", "node_id", "node_ids").Where("tenant_id = ?", tenantID).
		Where(`(node_id = ? OR id IN (SELECT deployment_id FROM deployment_node_requirements WHERE key = ? AND value = ?) OR id IN (SELECT deployment_id FROM instances WHERE node_id = ?) OR (node_ids NOT IN ('', 'null', '[]') AND node_ids <> '[' || node_id || ']'))`, node.ID, nodelabel.KeyNode, node.UUID, node.ID).
		Order("id").Find(&deps).Error; err != nil {
		return nil, err
	}
	if len(deps) == 0 {
		return deps, nil
	}
	deploymentIDs := make([]uint, 0, len(deps))
	for _, dep := range deps {
		deploymentIDs = append(deploymentIDs, dep.ID)
	}
	var explicit []DeploymentNodeRequirement
	if err := tx.Where("key = ? AND value = ? AND deployment_id IN ?", nodelabel.KeyNode, node.UUID, deploymentIDs).Find(&explicit).Error; err != nil {
		return nil, err
	}
	named := map[uint]bool{}
	for _, r := range explicit {
		named[r.DeploymentID] = true
	}
	var placed []struct{ DeploymentID uint }
	if err := tx.Model(&Instance{}).Select("DISTINCT deployment_id").Where("node_id = ? AND deployment_id IN ?", node.ID, deploymentIDs).Scan(&placed).Error; err != nil {
		return nil, err
	}
	for _, r := range placed {
		named[r.DeploymentID] = true
	}
	out := make([]Deployment, 0, len(deps))
	for _, d := range deps {
		ids, err := d.StoredNodeIDs()
		if err != nil {
			return nil, ErrStateChanged
		}
		if d.NodeID == node.ID || named[d.ID] || slices.Contains(ids, node.ID) {
			out = append(out, d)
		}
	}
	return out, nil
}

func validateRelatedDeletion(tx *gorm.DB, plan []RelatedDeploymentDeletion, ids []uint) ([]Deployment, error) {
	if len(ids) > RelatedDeletionLimit {
		return nil, ErrStateChanged
	}
	byID := map[uint]RelatedDeploymentDeletion{}
	for _, row := range plan {
		byID[row.ID] = row
	}
	seen := map[uint]bool{}
	deps := make([]Deployment, 0, len(ids))
	for _, id := range ids {
		row, ok := byID[id]
		if id == 0 || seen[id] || !ok || !row.CanDelete {
			return nil, ErrStateChanged
		}
		seen[id] = true
		var dep Deployment
		if err := tx.Select("id", "tenant_id", "name", "served_name", "desired_state").First(&dep, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, ErrStateChanged
			}
			return nil, err
		}
		deps = append(deps, dep)
	}
	return deps, nil
}

// CheckNodeRelatedDeletionForTenant performs the no-write preflight before
// SSH uninstall. The write transaction always checks it again afterwards.
func (s *Store) CheckNodeRelatedDeletionForTenant(uuid string, ids []uint, tenantID uint) error {
	return s.db.Transaction(func(tx *gorm.DB) error { _, err := nodeDeletionSelection(tx, uuid, ids, tenantID); return err })
}
func nodeDeletionSelection(tx *gorm.DB, uuid string, ids []uint, tenantID uint) ([]Deployment, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var n Node
	if err := tx.Where("uuid = ?", uuid).First(&n).Error; err != nil {
		return nil, missingRow(err)
	}
	deps, err := nodeRelatedDeployments(tx, &n, tenantID)
	if err != nil {
		return nil, err
	}
	plan, err := relatedDeletionRows(tx, deps)
	if err != nil {
		return nil, err
	}
	return validateRelatedDeletion(tx, plan, ids)
}

func (s *Store) DeleteModelWithStoppedDeployments(id uint, ids []uint) error {
	var scopedKeys []string
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Select("id").First(&Model{}, id).Error; err != nil {
			return missingRow(err)
		}
		var all []Deployment
		if err := tx.Select("id", "name", "desired_state").Where("model_id = ?", id).Find(&all).Error; err != nil {
			return err
		}
		plan, err := relatedDeletionRows(tx, all)
		if err != nil {
			return err
		}
		selected, err := validateRelatedDeletion(tx, plan, ids)
		if err != nil {
			return err
		}
		for i := range selected {
			keys, err := deleteDeploymentRecordsTx(tx, &selected[i])
			if err != nil {
				return err
			}
			scopedKeys = append(scopedKeys, keys...)
		}
		return deleteModelTx(tx, id)
	})
	if err != nil {
		return err
	}
	s.publishDeletedDeployments(ids, scopedKeys)
	s.Bus.PublishChange("model", uintKey(id), "deleted")
	return nil
}

// DeleteModelForTenant removes an unused model only when it belongs to the
// caller's tenant.  It is the tenant-scoped counterpart used by API batch
// deletion; the legacy method above remains for internal migration fixtures.
func (s *Store) DeleteModelForTenant(id, tenantID uint) error {
	if tenantID == 0 {
		return ErrTenantContextRequired
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := checkDeleteModelForTenant(tx, id, tenantID); err != nil {
			return err
		}
		if err := deleteModelFileRowsTx(tx, tx.Where("model_id = ?", id)); err != nil {
			return err
		}
		if err := tx.Where("model_id = ?", id).Delete(&Profile{}).Error; err != nil {
			return err
		}
		result := tx.Where("id = ? AND tenant_id = ?", id, tenantID).Delete(&Model{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrNotFound
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.Bus.PublishChange("model", uintKey(id), "deleted")
	return nil
}

func deleteModelTx(tx *gorm.DB, id uint) error {
	if err := checkDeleteModel(tx, id); err != nil {
		return err
	}
	if err := deleteModelFileRowsTx(tx, tx.Where("model_id = ?", id)); err != nil {
		return err
	}
	if err := tx.Where("model_id = ?", id).Delete(&Profile{}).Error; err != nil {
		return err
	}
	result := tx.Delete(&Model{}, id)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteNodeWithStoppedDeploymentsForTenant(uuid string, ids []uint, tenantID uint) error {
	if tenantID == 0 {
		return ErrTenantContextRequired
	}
	return s.deleteNodeWithStoppedDeployments(uuid, ids, tenantID)
}

func (s *Store) deleteNodeWithStoppedDeployments(uuid string, ids []uint, tenantID uint) error {
	var node *Node
	var removals []InstanceEvent
	var scopedKeys []string
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if len(ids) > 0 {
			selected, err := nodeDeletionSelection(tx, uuid, ids, tenantID)
			if err != nil {
				return err
			}
			for i := range selected {
				keys, err := deleteDeploymentRecordsTx(tx, &selected[i])
				if err != nil {
					return err
				}
				scopedKeys = append(scopedKeys, keys...)
			}
		}
		var err error
		node, removals, err = deleteNodeRecordsTx(tx, uuid)
		return err
	})
	if err != nil {
		return err
	}
	s.publishDeletedDeployments(ids, scopedKeys)
	for _, ev := range removals {
		s.observe(ev, nil)
	}
	s.publishNode(uuid, fmt.Sprintf("deleted:%d", node.ID))
	s.publishNodeFleet(node.ID, NodeDeleted)
	return nil
}

func deleteDeploymentRecordsTx(tx *gorm.DB, dep *Deployment) ([]string, error) {
	held, err := deploymentCloudCardsTx(tx, dep)
	if err != nil {
		return nil, err
	}
	if held > 0 {
		return nil, ErrStateChanged
	}
	if err := releaseTenantReservationsTx(tx, dep.TenantID, "deployment", dep.ID, time.Now().UTC()); err != nil {
		return nil, err
	}
	if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&DeletedDeployment{ID: dep.ID, TenantID: dep.TenantID, Name: dep.Name, ServedName: dep.ServedName, DeletedAt: time.Now().UTC()}).Error; err != nil {
		return nil, err
	}
	if err := tx.Where("deployment_id = ?", dep.ID).Delete(&DeploymentNodeRequirement{}).Error; err != nil {
		return nil, err
	}
	if err := tx.Where("deployment_id = ?", dep.ID).Delete(&LifecycleSchedule{}).Error; err != nil {
		return nil, err
	}
	keys, err := dropDeploymentGrants(tx, dep.ID)
	if err != nil {
		return nil, err
	}
	result := tx.Delete(&Deployment{}, dep.ID)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, ErrNotFound
	}
	return keys, nil
}
func (s *Store) publishDeletedDeployments(ids []uint, keys []string) {
	for _, prefix := range keys {
		s.apiKeys.forget(prefix)
	}
	for _, id := range ids {
		s.Bus.PublishChange("deployment", uintKey(id), "deleted")
	}
}

func deleteNodeRecordsTx(tx *gorm.DB, uuid string) (*Node, []InstanceEvent, error) {
	var removals []InstanceEvent
	var n Node
	err := tx.Where("uuid = ?", uuid).First(&n).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	// Rows only waiting to be removed from the node (a replica moved
	// away while it was offline keeps its row until the node confirms)
	// go with it; any other instance means a deployment still runs here.
	leaving := []string{proto.InstRemoving, proto.InstPendingRemoval}
	var instanceCount int64
	if err := tx.Model(&Instance{}).Where("node_id = ? AND state NOT IN ?", n.ID, leaving).Count(&instanceCount).Error; err != nil {
		return nil, nil, err
	}
	if instanceCount > 0 {
		return nil, nil, fmt.Errorf("node %s has %d instance(s); stop deployments before deleting the node", uuid, instanceCount)
	}
	var gone []Instance
	if err := tx.Where("node_id = ? AND state IN ?", n.ID, leaving).Find(&gone).Error; err != nil {
		return nil, nil, err
	}
	for i := range gone {
		removed, err := deleteInstanceRecords(tx, &gone[i])
		if err != nil {
			return nil, nil, err
		}
		removals = append(removals, removed...)
	}
	if err := checkNoCacheDeletion(tx.Where("node_id = ? OR (node_id = 0 AND writer_node_id = ?)", n.ID, n.ID)); err != nil {
		return nil, nil, err
	}
	if err := deleteNodeStorageRecords(tx, n.ID); err != nil {
		return nil, nil, err
	}
	if err := deleteModelFileRowsTx(tx, tx.Where("node_id = ?", n.ID)); err != nil {
		return nil, nil, err
	}
	if err := tx.Where("node_id = ?", n.ID).Delete(&ImageNode{}).Error; err != nil {
		return nil, nil, err
	}
	if err := tx.Where("node_id = ?", n.ID).Delete(&ProviderBootstrapToken{}).Error; err != nil {
		return nil, nil, err
	}
	if err := tx.Where("node_id = ?", n.ID).Delete(&NodeSSHCredential{}).Error; err != nil {
		return nil, nil, err
	}
	if err := tx.Model(&ProviderInstance{}).Where("node_id = ?", n.ID).Update("node_id", 0).Error; err != nil {
		return nil, nil, err
	}
	if err := tx.Where("node_id = ?", n.ID).Delete(&NetworkAttachment{}).Error; err != nil {
		return nil, nil, err
	}
	if err := tx.Where("node_id = ?", n.ID).Delete(&GPU{}).Error; err != nil {
		return nil, nil, err
	}
	if err := tx.Where("node_id = ?", n.ID).Delete(&CardHealthEpisode{}).Error; err != nil {
		return nil, nil, err
	}
	if err := rememberDeletedNode(tx, n, time.Now().UTC()); err != nil {
		return nil, nil, err
	}
	if err := forgetSlurmListedNode(tx, n); err != nil {
		return nil, nil, err
	}
	if err := tx.Delete(&Node{}, n.ID).Error; err != nil {
		return nil, nil, err
	}
	return &n, removals, nil
}
