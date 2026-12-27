package store

import (
	"time"

	"gorm.io/gorm"
)

// TenantManageableResourceIDs filters a page of platform resources in one
// query. An empty page never expands to all grants of the tenant.
func (s *Store) TenantManageableResourceIDs(tenantID uint, resourceType string, resourceIDs ...uint) (map[uint]bool, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	out := make(map[uint]bool, len(resourceIDs))
	if len(resourceIDs) == 0 {
		return out, nil
	}
	ids, err := s.resourceIDsForTenantAction(tenantID, resourceType, GrantActionManage, resourceIDs...)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// resourceIDsForTenantAction reads only this tenant's currently valid grants.
// Actions are decoded by the same typed grant rules as GPU projections.
func (s *Store) resourceIDsForTenantAction(tenantID uint, resourceType, action string, resourceIDs ...uint) ([]uint, error) {
	return resourceIDsForTenantActionInDB(s.reader(), tenantID, resourceType, action, resourceIDs...)
}

func resourceIDsForTenantActionInDB(db *gorm.DB, tenantID uint, resourceType, action string, resourceIDs ...uint) ([]uint, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	now := time.Now().UTC()
	var grants []TenantResourceGrant
	query := db.Where("tenant_id = ? AND resource_type = ? AND status = ? AND valid_from <= ? AND (valid_until IS NULL OR valid_until > ?)", tenantID, resourceType, GrantStatusActive, now, now)
	if len(resourceIDs) != 0 {
		query = query.Where("resource_id IN ?", resourceIDs)
	}
	if err := query.Find(&grants).Error; err != nil {
		return nil, err
	}
	ids := make([]uint, 0, len(grants))
	for _, grant := range grants {
		if grantAllowsAction(grant.Actions, action) {
			ids = append(ids, grant.ResourceID)
		}
	}
	return ids, nil
}
