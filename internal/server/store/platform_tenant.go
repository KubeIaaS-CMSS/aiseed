package store

import (
	"errors"
	"fmt"
	"strings"
	"time"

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

// ForceStopDeploymentForTenant records the platform escape hatch and the
// desired-state change in one transaction. A successful stop cannot commit
// without its platform audit event.
func (s *Store) ForceStopDeploymentForTenantWithAudit(tenantID, id uint, event AuditEvent) error {
	if tenantID == 0 || id == 0 || !validTenantPlatformAudit(event) {
		return ErrAuditCrossTenantReasonRequired
	}
	event.TenantID = tenantID
	event.TargetTenantID = &tenantID
	event.Action = "platform.deployment.force_stop"
	event.ResourceType = "deployment"
	event.ResourceID = fmt.Sprint(id)
	event.ResultCode = "OK"
	auditChainMu.Lock()
	defer auditChainMu.Unlock()
	err := s.db.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&Deployment{}).
			Where("id = ? AND tenant_id = ? AND desired_state <> ?", id, tenantID, DeployDeleting).
			Updates(map[string]any{"desired_state": string(DeployStopped), "restart_requested_at": nil, "updated_at": time.Now().UTC()})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			var dep Deployment
			if err := tx.Where("id = ? AND tenant_id = ?", id, tenantID).First(&dep).Error; err != nil {
				return sessionLookupError(err)
			}
			return ErrStateChanged
		}
		if err := appendAuditEventTx(tx, &event); err != nil {
			return errors.Join(ErrAuditWriteFailed, err)
		}
		return nil
	})
	if err == nil {
		s.Bus.PublishChange("deployment", uintKey(id), "state:"+string(DeployStopped))
	}
	return err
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
