package store

import (
	"errors"
	"time"

	"gorm.io/gorm"
)

// InstanceByUUIDForTenant resolves ownership through the deployment in the
// same read; an instance cannot carry an independently mutable tenant fact.
func (s *Store) InstanceByUUIDForTenant(uuid string, tenantID uint) (*Instance, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var row Instance
	err := s.reader().Table("instances AS i").Select("i.*").Joins("JOIN deployments d ON d.id = i.deployment_id").Where("i.uuid = ? AND d.tenant_id = ?", uuid, tenantID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &row, err
}

// InstancesForNodeForTenant keeps shared-node workload identity tenant-local.
func (s *Store) InstancesForNodeForTenant(nodeID, tenantID uint, limit int) ([]Instance, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	var rows []Instance
	err := s.reader().Table("instances AS i").Select("i.*").Joins("JOIN deployments d ON d.id = i.deployment_id").Where("i.node_id = ? AND d.tenant_id = ?", nodeID, tenantID).Order("i.id").Limit(limit).Find(&rows).Error
	return rows, err
}

// InstancesForDeploymentForTenant keeps a deployment's full replica set
// tenant-local. Unlike the bounded node listing this is used by lifecycle
// operations that must inspect every replica before transitioning it.
func (s *Store) InstancesForDeploymentForTenant(depID, tenantID uint) ([]Instance, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var rows []Instance
	err := s.reader().Table("instances AS i").Select("i.*").Joins("JOIN deployments d ON d.id = i.deployment_id").Where("i.deployment_id = ? AND d.tenant_id = ?", depID, tenantID).Order("i.id desc").Find(&rows).Error
	return rows, err
}

// InstanceUUIDsForTenant returns the instance identities a tenant may use in
// an observation query. Logs live in a shared observation backend and carry
// instance UUIDs, so the API resolves this bounded allow-list before running a
// broad tenant log query.
func (s *Store) InstanceUUIDsForTenant(tenantID uint, limit int) ([]string, error) {
	return s.InstanceUUIDsMatchingForTenant(tenantID, "", nil, limit)
}

// InstanceUUIDsMatchingForTenant bounds the matching set, not the tenant's
// entire fleet. Prefixes are literal, including SQL wildcard characters.
func (s *Store) InstanceUUIDsMatchingForTenant(tenantID uint, prefix string, exact []string, limit int) ([]string, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	if limit <= 0 {
		limit = 64
	}
	var rows []struct{ UUID string }
	q := s.reader().Table("instances AS i").Select("i.uuid").Joins("JOIN deployments d ON d.id = i.deployment_id").Where("d.tenant_id = ? AND i.uuid <> ''", tenantID)
	if prefix != "" {
		q = q.Where("substr(i.uuid, 1, length(?)) = ?", prefix, prefix)
	}
	if len(exact) > 0 {
		q = q.Where("i.uuid IN ?", exact)
	}
	err := q.Order("i.id DESC").Limit(limit + 1).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	if len(rows) > limit {
		return nil, ErrTenantLogScopeTooLarge
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.UUID)
	}
	return out, nil
}

// tenantGPUQuery grants no implicit access to newly discovered nodes. The
// existence of any historical GPU grant activates its node's narrower device
// scope, so expiration or revocation cannot widen that scope to every card.
// Actions are decoded by the same rule as the other grant projections.
func (s *Store) tenantGPUQuery(tenantID uint, action string) (*gorm.DB, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	grants, err := s.ListTenantResourceGrants(tenantID, ResourceTypeNode)
	if err != nil {
		return nil, err
	}
	var nodes []uint
	now := time.Now().UTC()
	for _, grant := range grants {
		if !grant.ValidFrom.After(now) && (grant.ValidUntil == nil || grant.ValidUntil.After(now)) && grantAllowsAction(grant.Actions, action) {
			nodes = append(nodes, grant.ResourceID)
		}
	}
	query := s.reader().Where("g.node_id IN ?", nodes)
	if len(nodes) == 0 {
		return query, nil
	}
	var devices []struct {
		TenantResourceGrant
		NodeID uint
	}
	err = s.reader().Table("tenant_resource_grants AS r").Select("r.*, g.node_id AS node_id").Joins("JOIN gpus g ON g.id = r.resource_id").Where("r.tenant_id = ? AND r.resource_type = ? AND g.node_id IN ?", tenantID, ResourceTypeGPU, nodes).Scan(&devices).Error
	if err != nil {
		return nil, err
	}
	restricted := map[uint]bool{}
	var restrictedNodes, allowed []uint
	for _, device := range devices {
		if !restricted[device.NodeID] {
			restricted[device.NodeID] = true
			restrictedNodes = append(restrictedNodes, device.NodeID)
		}
		grant := device.TenantResourceGrant
		if grant.Status == GrantStatusActive && !grant.ValidFrom.After(now) && (grant.ValidUntil == nil || grant.ValidUntil.After(now)) && grantAllowsAction(grant.Actions, action) {
			allowed = append(allowed, grant.ResourceID)
		}
	}
	if len(restrictedNodes) > 0 {
		query = query.Where("g.node_id NOT IN ? OR g.id IN ?", restrictedNodes, allowed)
	}
	return query, nil
}

// OnlineGPUGroupsForTenant retains SQL aggregation while restricting nodes
// and optional GPU sub-scopes before the cards reach the grouping operation.
func (s *Store) OnlineGPUGroupsForTenant(tenantID uint) ([]OnlineGPUGroup, error) {
	query, err := s.tenantGPUQuery(tenantID, GrantActionRead)
	if err != nil {
		return nil, err
	}
	return s.onlineGPUGroups(query)
}
