package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
)

var (
	ErrAuditWriteFailed               = errors.New("audit write failed")
	ErrAuditCrossTenantReasonRequired = errors.New("cross-tenant audit events require a reason")
	ErrAuditSensitiveDetails          = errors.New("audit details contain sensitive data")
	ErrAuditDetailsJSON               = errors.New("audit details must be a JSON object")
	ErrAuditIntegrity                 = errors.New("audit integrity chain is invalid")
)

var auditChainMu sync.Mutex

type auditIntegrityPayload struct {
	ID            uint      `json:"id"`
	TenantID      uint      `json:"tenant_id"`
	ActorTenantID uint      `json:"actor_tenant_id"`
	TargetTenant  *uint     `json:"target_tenant_id,omitempty"`
	ActorUserID   uint      `json:"actor_user_id"`
	PrincipalKind string    `json:"principal_kind"`
	Action        string    `json:"action"`
	ResourceType  string    `json:"resource_type"`
	ResourceID    string    `json:"resource_id"`
	ResultCode    string    `json:"result_code"`
	CorrelationID string    `json:"correlation_id"`
	Reason        string    `json:"reason"`
	Details       string    `json:"details"`
	PreviousHash  string    `json:"previous_hash"`
	CreatedAt     time.Time `json:"created_at"`
}

func (e *AuditEvent) integrityPayload() auditIntegrityPayload {
	return auditIntegrityPayload{ID: e.ID, TenantID: e.TenantID, ActorTenantID: e.ActorTenantID, TargetTenant: e.TargetTenantID, ActorUserID: e.ActorUserID, PrincipalKind: e.PrincipalKind, Action: e.Action, ResourceType: e.ResourceType, ResourceID: e.ResourceID, ResultCode: e.ResultCode, CorrelationID: e.CorrelationID, Reason: e.Reason, Details: e.Details, PreviousHash: e.PreviousHash, CreatedAt: e.CreatedAt.UTC()}
}

func auditHash(e *AuditEvent) (string, error) {
	raw, err := json.Marshal(e.integrityPayload())
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(append([]byte("aiseed.audit.v1\n"), raw...))
	return hex.EncodeToString(sum[:]), nil
}

func validateAuditDetails(details string) error {
	if strings.TrimSpace(details) == "" {
		return nil
	}
	var value any
	if err := json.Unmarshal([]byte(details), &value); err != nil {
		return fmt.Errorf("%w: %v", ErrAuditDetailsJSON, err)
	}
	if _, ok := value.(map[string]any); !ok {
		return ErrAuditDetailsJSON
	}
	var walk func(any) bool
	walk = func(v any) bool {
		switch x := v.(type) {
		case map[string]any:
			for key, child := range x {
				normalized := strings.ToLower(strings.NewReplacer("_", "", "-", "", " ", "").Replace(key))
				for _, forbidden := range []string{"password", "passwd", "token", "secret", "apikey", "privatekey", "sshkey", "prompt", "filecontent", "querysecret"} {
					if strings.Contains(normalized, forbidden) {
						return false
					}
				}
				if normalized == "url" {
					if text, ok := child.(string); ok && strings.Contains(text, "?") {
						return false
					}
				}
				if !walk(child) {
					return false
				}
			}
		case []any:
			for _, child := range x {
				if !walk(child) {
					return false
				}
			}
		}
		return true
	}
	if !walk(value) {
		return ErrAuditSensitiveDetails
	}
	return nil
}

// AppendAuditEvent appends an event and never updates or deletes old events.
// Callers should pass only stable, non-secret details.
func (s *Store) AppendAuditEvent(event *AuditEvent) error {
	if event == nil {
		return nil
	}
	if err := validateAuditEvent(event); err != nil {
		return err
	}
	auditChainMu.Lock()
	defer auditChainMu.Unlock()
	return s.db.Transaction(func(tx *gorm.DB) error { return appendAuditEventTx(tx, event) })
}

func validateAuditEvent(event *AuditEvent) error {
	if event.TargetTenantID != nil && event.ActorTenantID != 0 && *event.TargetTenantID != event.ActorTenantID && strings.TrimSpace(event.Reason) == "" {
		return ErrAuditCrossTenantReasonRequired
	}
	return validateAuditDetails(event.Details)
}

// appendAuditEventTx appends an event to the caller's transaction. Callers
// that use it directly must hold auditChainMu for the whole transaction so
// concurrent writers cannot observe the same previous hash.
func appendAuditEventTx(tx *gorm.DB, event *AuditEvent) error {
	if event == nil {
		return nil
	}
	if err := validateAuditEvent(event); err != nil {
		return err
	}
	if event.CreatedAt.IsZero() {
		event.CreatedAt = time.Now().UTC()
	}
	var previous AuditEvent
	if err := tx.Order("id desc").First(&previous).Error; err == nil {
		event.PreviousHash = previous.IntegrityHash
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err := tx.Create(event).Error; err != nil {
		return err
	}
	hash, err := auditHash(event)
	if err != nil {
		return err
	}
	event.IntegrityHash = hash
	return tx.Model(&AuditEvent{}).Where("id = ?", event.ID).Update("integrity_hash", hash).Error
}

// VerifyAuditChain checks every persisted event in insertion order. It never
// repairs history; callers may use it before exporting or restoring a ledger.
func (s *Store) VerifyAuditChain() error {
	var rows []AuditEvent
	if err := s.db.Order("id asc").Find(&rows).Error; err != nil {
		return err
	}
	previous := ""
	for _, row := range rows {
		if row.PreviousHash != previous {
			return fmt.Errorf("%w: event %d previous hash mismatch", ErrAuditIntegrity, row.ID)
		}
		want, err := auditHash(&row)
		if err != nil {
			return err
		}
		if row.IntegrityHash == "" || row.IntegrityHash != want {
			return fmt.Errorf("%w: event %d hash mismatch", ErrAuditIntegrity, row.ID)
		}
		previous = row.IntegrityHash
	}
	return nil
}

// ListAuditEventsForTenant returns only events whose effective tenant scope is
// the requested tenant. It is the ordinary tenant-facing read path and never
// falls back to an unscoped query.
func (s *Store) ListAuditEventsForTenant(tenantID uint, limit int) ([]AuditEvent, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	var rows []AuditEvent
	err := s.reader().Where("tenant_id = ? AND target_tenant_id IS NULL", tenantID).Order("id desc").Limit(limit).Find(&rows).Error
	return rows, err
}

// ListAuditEventsPlatform is reserved for an explicit platform-admin path.
// Callers must apply the platform authorization before invoking it.
func (s *Store) ListAuditEventsPlatform(limit int) ([]AuditEvent, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	var rows []AuditEvent
	err := s.reader().Order("id desc").Limit(limit).Find(&rows).Error
	return rows, err
}

// ListAuditEventsPlatformForTenant returns platform-visible audit rows for one
// explicitly selected target tenant. Callers must perform platform capability
// and reason validation before invoking this method.
func (s *Store) ListAuditEventsPlatformForTenant(tenantID uint, limit int) ([]AuditEvent, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	var rows []AuditEvent
	err := s.reader().Where("tenant_id = ?", tenantID).Order("id desc").Limit(limit).Find(&rows).Error
	return rows, err
}

func auditDetails(v any) string {
	if v == nil {
		return ""
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(raw)
}
