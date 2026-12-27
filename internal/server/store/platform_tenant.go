package store

import (
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// CreatePlatformTenant commits the tenant, initial membership and both audit
// records together. The API independently authenticates the platform capability.
func (s *Store) CreatePlatformTenant(slug, name string, ownerUserID uint, event AuditEvent) (*Tenant, error) {
	if !validTenantPlatformAudit(event) {
		return nil, ErrAuditCrossTenantReasonRequired
	}
	return s.createTenant(slug, name, ownerUserID, event.ActorUserID, &event)
}

// UpdatePlatformTenantStatus includes session revocation in the same transaction
// as the status and platform audit. Revocation is published only after commit.
func (s *Store) UpdatePlatformTenantStatus(tenantID uint, status string, event AuditEvent) error {
	if !validTenantPlatformAudit(event) {
		return ErrAuditCrossTenantReasonRequired
	}
	return s.updateTenantStatus(tenantID, status, event.ActorUserID, &event)
}

func validTenantPlatformAudit(event AuditEvent) bool {
	return event.ActorUserID != 0 && event.ActorTenantID != 0 && event.PrincipalKind == "platform_capability" && strings.TrimSpace(event.Reason) != "" && strings.TrimSpace(event.CorrelationID) != ""
}

func appendTenantPlatformAuditTx(tx *gorm.DB, event *AuditEvent, target uint, action, details string) error {
	if event == nil {
		return nil
	}
	event.TenantID, event.TargetTenantID = target, &target
	event.Action, event.ResourceType, event.ResourceID, event.ResultCode = action, "tenant", fmt.Sprint(target), "OK"
	event.Details = details
	if err := appendAuditEventTx(tx, event); err != nil {
		return errors.Join(ErrAuditWriteFailed, err)
	}
	return nil
}
