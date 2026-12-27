package store

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

// GrantPlatformTenantResource is the explicit platform authorization path.
// The caller authenticates platform capability; the durable grant and its
// cross-tenant audit event commit together, or neither is changed.
func (s *Store) GrantPlatformTenantResource(tenantID, resourceID uint, resourceType string, actions []string, event AuditEvent) (*TenantResourceGrant, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	if event.ActorUserID == 0 || strings.TrimSpace(event.Reason) == "" || strings.TrimSpace(event.CorrelationID) == "" {
		return nil, ErrAuditCrossTenantReasonRequired
	}
	event.TenantID = tenantID
	event.TargetTenantID = &tenantID
	event.Action, event.ResourceType, event.ResourceID, event.ResultCode = "platform.grant.upsert", resourceType, fmt.Sprint(resourceID), "OK"
	return s.grantTenantResource(tenantID, resourceID, event.ActorUserID, resourceType, actions, time.Time{}, nil, false, &event, nil)
}

func validatePlatformGrantTarget(tx *gorm.DB, tenantID uint, resourceType string, resourceID uint) error {
	var tenant Tenant
	if err := tx.First(&tenant, tenantID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		return err
	}
	var entity any
	switch resourceType {
	case ResourceTypeNode:
		entity = &Node{}
	case ResourceTypeGPU:
		entity = &GPU{}
	case ResourceTypeStorage:
		entity = &Storage{}
	case ResourceTypeProvider:
		entity = &Provider{}
	case ResourceTypeKubeCluster:
		entity = &KubeCluster{}
	case ResourceTypeSlurmCluster:
		entity = &SlurmCluster{}
	default:
		return errors.New("unknown resource grant type")
	}
	var count int64
	if err := tx.Model(entity).Where("id = ?", resourceID).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return ErrNotFound
	}
	return nil
}
