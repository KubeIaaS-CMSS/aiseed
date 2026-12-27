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
	} else if errors.Is(err, gorm.ErrRecordNotFound) {
		// A retention sweep may have pruned every earlier event: the chain
		// continues from the anchor that sweep left behind.
		anchor, anchorErr := loadAuditAnchor(tx)
		if anchorErr != nil {
			return anchorErr
		}
		event.PreviousHash = anchor.IntegrityHash
	} else {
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

// auditAnchorSetting is the chain checkpoint a retention sweep leaves when it
// prunes old events. It names the last pruned event and its hash, so the
// remaining ledger stays verifiable from that point instead of restarting at
// an empty previous hash.
const auditAnchorSetting = "audit.chain_anchor"

type auditChainAnchor struct {
	UpToID        uint   `json:"up_to_id"`
	IntegrityHash string `json:"integrity_hash"`
}

func loadAuditAnchor(tx *gorm.DB) (auditChainAnchor, error) {
	var row Setting
	err := tx.First(&row, "key = ?", auditAnchorSetting).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return auditChainAnchor{}, nil
	}
	if err != nil {
		return auditChainAnchor{}, err
	}
	var anchor auditChainAnchor
	if err := json.Unmarshal([]byte(row.Value), &anchor); err != nil || (anchor.UpToID == 0 && anchor.IntegrityHash != "") {
		return auditChainAnchor{}, fmt.Errorf("%w: audit chain anchor is unreadable", ErrAuditIntegrity)
	}
	return anchor, nil
}

func saveAuditAnchorTx(tx *gorm.DB, anchor auditChainAnchor) error {
	raw, err := json.Marshal(anchor)
	if err != nil {
		return err
	}
	return tx.Save(&Setting{Key: auditAnchorSetting, Value: string(raw), UpdatedAt: time.Now().UTC()}).Error
}

// VerifyAuditChain checks every persisted event in insertion order. It never
// repairs history; callers may use it before exporting or restoring a ledger.
// The check serializes with writers so an append in flight is seen complete.
func (s *Store) VerifyAuditChain() error {
	auditChainMu.Lock()
	defer auditChainMu.Unlock()
	anchor, err := loadAuditAnchor(s.db)
	if err != nil {
		return err
	}
	var rows []AuditEvent
	if err := s.db.Order("id asc").Find(&rows).Error; err != nil {
		return err
	}
	previous := anchor.IntegrityHash
	for _, row := range rows {
		if anchor.UpToID != 0 && row.ID <= anchor.UpToID {
			return fmt.Errorf("%w: event %d precedes the retained chain anchor", ErrAuditIntegrity, row.ID)
		}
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

// AuditIntegrityReport is the outcome of checking a set of audit events
// against their recorded hashes.
type AuditIntegrityReport struct {
	EventsChecked   int       `json:"events_checked"`
	Verified        bool      `json:"verified"`
	FirstMismatchID uint      `json:"first_mismatch_id,omitempty"`
	CheckedAt       time.Time `json:"checked_at"`
}

// VerifyTenantAuditIntegrity recomputes every tenant-visible event's hash. It
// only reads the tenant's own rows, so a tenant can prove its ledger has not
// been altered without learning about other tenants' events.
func (s *Store) VerifyTenantAuditIntegrity(tenantID uint) (AuditIntegrityReport, error) {
	if tenantID == 0 {
		return AuditIntegrityReport{}, ErrTenantContextRequired
	}
	auditChainMu.Lock()
	defer auditChainMu.Unlock()
	report := AuditIntegrityReport{Verified: true, CheckedAt: time.Now().UTC()}
	var rows []AuditEvent
	if err := s.db.Where("tenant_id = ? AND target_tenant_id IS NULL", tenantID).Order("id asc").Find(&rows).Error; err != nil {
		return report, err
	}
	for i := range rows {
		report.EventsChecked++
		want, err := auditHash(&rows[i])
		if err != nil {
			return report, err
		}
		if rows[i].IntegrityHash == "" || rows[i].IntegrityHash != want {
			report.Verified = false
			if report.FirstMismatchID == 0 {
				report.FirstMismatchID = rows[i].ID
			}
		}
	}
	return report, nil
}

// auditExportDigestDomain separates the export digest from every other hash
// this server computes.
const auditExportDigestDomain = "aiseed.audit.export.v1\n"

// AuditExport is one page of a tenant's audit ledger, oldest first, with the
// evidence needed to verify it: each event carries its previous and own hash,
// and Digest is the SHA-256 of the domain line followed by one
// "<id>:<integrity_hash>\n" line per exported event, in order.
type AuditExport struct {
	TenantID    uint
	ExportedAt  time.Time
	AfterID     uint
	NextAfterID uint
	Events      []AuditEvent
	Integrity   AuditIntegrityReport
	Digest      string
}

// ExportAuditEventsForTenant returns the tenant-visible events after afterID
// in insertion order. Cross-tenant platform events are excluded, exactly as
// in the ordinary tenant audit read.
func (s *Store) ExportAuditEventsForTenant(tenantID, afterID uint, limit int) (AuditExport, error) {
	if tenantID == 0 {
		return AuditExport{}, ErrTenantContextRequired
	}
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	auditChainMu.Lock()
	defer auditChainMu.Unlock()
	out := AuditExport{TenantID: tenantID, ExportedAt: time.Now().UTC(), AfterID: afterID, Events: []AuditEvent{}}
	var rows []AuditEvent
	if err := s.db.Where("tenant_id = ? AND target_tenant_id IS NULL AND id > ?", tenantID, afterID).
		Order("id asc").Limit(limit + 1).Find(&rows).Error; err != nil {
		return out, err
	}
	if len(rows) > limit {
		rows = rows[:limit]
		out.NextAfterID = rows[limit-1].ID
	}
	out.Events = rows
	report := AuditIntegrityReport{Verified: true, CheckedAt: out.ExportedAt}
	digest := sha256.New()
	_, _ = digest.Write([]byte(auditExportDigestDomain))
	for i := range rows {
		report.EventsChecked++
		want, err := auditHash(&rows[i])
		if err != nil {
			return out, err
		}
		if rows[i].IntegrityHash == "" || rows[i].IntegrityHash != want {
			report.Verified = false
			if report.FirstMismatchID == 0 {
				report.FirstMismatchID = rows[i].ID
			}
		}
		_, _ = fmt.Fprintf(digest, "%d:%s\n", rows[i].ID, rows[i].IntegrityHash)
	}
	out.Integrity = report
	out.Digest = hex.EncodeToString(digest.Sum(nil))
	return out, nil
}

// MaxAuditRetentionDays bounds the configurable audit retention window.
const MaxAuditRetentionDays = 3650

var ErrAuditRetentionInvalid = errors.New("audit retention days must be between 0 and 3650")

// AuditRetentionPolicy is how long audit events are kept. Zero keeps them
// forever. Only the controlled cleanup task prunes events, and only a prefix
// of the chain, so the remaining ledger stays verifiable.
type AuditRetentionPolicy struct {
	RetentionDays int `json:"retention_days"`
}

func (s *Store) AuditRetention() AuditRetentionPolicy {
	raw := s.GetSetting(SettingAuditRetention)
	if raw == "" {
		return AuditRetentionPolicy{}
	}
	var policy AuditRetentionPolicy
	if json.Unmarshal([]byte(raw), &policy) != nil || policy.RetentionDays < 0 || policy.RetentionDays > MaxAuditRetentionDays {
		return AuditRetentionPolicy{}
	}
	return policy
}

func (s *Store) SetAuditRetention(days int) error {
	if days < 0 || days > MaxAuditRetentionDays {
		return ErrAuditRetentionInvalid
	}
	raw, err := json.Marshal(AuditRetentionPolicy{RetentionDays: days})
	if err != nil {
		return err
	}
	return s.SetSetting(SettingAuditRetention, string(raw))
}

// AuditRetentionSweep reports what a retention sweep pruned.
type AuditRetentionSweep struct {
	Deleted       int64 `json:"deleted"`
	UpToID        uint  `json:"up_to_id,omitempty"`
	RetentionDays int   `json:"retention_days"`
}

// SweepAuditRetention deletes the expired prefix of the audit chain and
// records the prune as a new audit event in the same transaction. The anchor
// it leaves keeps the remaining chain verifiable.
func (s *Store) SweepAuditRetention(now time.Time) (AuditRetentionSweep, error) {
	policy := s.AuditRetention()
	out := AuditRetentionSweep{RetentionDays: policy.RetentionDays}
	if policy.RetentionDays <= 0 {
		return out, nil
	}
	cutoff := now.UTC().Add(-time.Duration(policy.RetentionDays) * 24 * time.Hour)
	auditChainMu.Lock()
	defer auditChainMu.Unlock()
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var last AuditEvent
		err := tx.Where("created_at < ?", cutoff).Order("id desc").First(&last).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&AuditEvent{}).Where("id <= ?", last.ID).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return nil
		}
		if err := tx.Where("id <= ?", last.ID).Delete(&AuditEvent{}).Error; err != nil {
			return err
		}
		if err := saveAuditAnchorTx(tx, auditChainAnchor{UpToID: last.ID, IntegrityHash: last.IntegrityHash}); err != nil {
			return err
		}
		event := &AuditEvent{
			TenantID: 0, ActorTenantID: 0, PrincipalKind: "system",
			Action: "audit.retention.prune", ResourceType: "audit", ResourceID: fmt.Sprint(last.ID), ResultCode: "OK",
			Details: auditDetails(map[string]any{"deleted": count, "up_to_id": last.ID, "retention_days": policy.RetentionDays}),
		}
		if err := appendAuditEventTx(tx, event); err != nil {
			return errors.Join(ErrAuditWriteFailed, err)
		}
		out.Deleted, out.UpToID = count, last.ID
		return nil
	})
	if err != nil {
		return AuditRetentionSweep{RetentionDays: policy.RetentionDays}, err
	}
	return out, nil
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
