package store

import (
	"context"
	"errors"
	"strconv"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrDeploymentGrantCleanupPending = errors.New("affected instances still await cleanup confirmation")
	ErrDeploymentGrantPlacement      = errors.New("no currently authorized placement matches the deployment")
)

// ResumeDeploymentScheduling clears a grant drain only after checking placement
// with reads bound to the same transaction that changes the deployment.
func (s *Store) ResumeDeploymentScheduling(ctx context.Context, tenantID, id uint, event AuditEvent, checkPlacement func(*Store, *Deployment) error) error {
	if tenantID == 0 || id == 0 || !validTenantPlatformAudit(event) {
		return ErrAuditCrossTenantReasonRequired
	}
	if checkPlacement == nil {
		return ErrDeploymentGrantPlacement
	}
	event.TenantID, event.TargetTenantID = tenantID, &tenantID
	event.Action, event.ResourceType = "platform.deployment.resume_scheduling", "deployment"
	event.ResourceID, event.ResultCode = strconv.FormatUint(uint64(id), 10), "OK"
	err := func() error {
		// Grant writes also hold this lock through commit.
		auditChainMu.Lock()
		defer auditChainMu.Unlock()
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var dep Deployment
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("tenant_id = ?", tenantID).Take(&dep, id).Error; err != nil {
				return sessionLookupError(err)
			}
			if (dep.State != DeployActive && dep.State != DeployStopped) ||
				!dep.ExpansionBlocked || dep.ExpansionBlockReason != GrantDrainMessage {
				return ErrStateChanged
			}
			tenant, err := lockQuotaTenant(tx, tenantID)
			if err != nil {
				return sessionLookupError(err)
			}
			if tenant.Status != TenantStatusActive {
				return ErrTenantSuspended
			}
			var pending Instance
			err = tx.Select("id").Where("deployment_id = ? AND grant_drain_started_at IS NOT NULL", id).Take(&pending).Error
			if err == nil {
				return ErrDeploymentGrantCleanupPending
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if err := checkPlacement(&Store{db: tx, backend: s.backend}, &dep); err != nil {
				return err
			}
			if err := tx.Model(&dep).Updates(map[string]any{
				"expansion_blocked": false, "expansion_block_reason": "", "updated_at": time.Now().UTC(),
			}).Error; err != nil {
				return err
			}
			if err := appendAuditEventTx(tx, &event); err != nil {
				return errors.Join(ErrAuditWriteFailed, err)
			}
			return nil
		})
	}()
	if err == nil {
		s.Bus.PublishChange("deployment", uintKey(id), "grant-drain-cleared")
	}
	return err
}
