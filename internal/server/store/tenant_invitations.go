package store

import (
	"errors"
	"fmt"
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const TenantInvitationLifetime = 24 * time.Hour
const TenantInvitationPageSize = 100

var ErrTenantInvitationInvalid = errors.New("tenant invitation is invalid")

// TenantInvitation is a pending membership offer. Consumption and revocation
// remove it; their durable history lives in the tenant audit log.
type TenantInvitation struct {
	ID              uint      `gorm:"primaryKey"`
	TenantID        uint      `gorm:"not null;index:idx_tenant_invitation_expiration,priority:1"`
	RecipientUserID uint      `gorm:"not null"`
	IssuerUserID    uint      `gorm:"not null"`
	IssuerVersion   uint64    `gorm:"not null"`
	Role            string    `gorm:"not null"`
	TokenHash       string    `gorm:"size:64;not null;uniqueIndex"`
	ExpiresAt       time.Time `gorm:"not null;index:idx_tenant_invitation_expiration,priority:2"`
}

func migrateTenantInvitations(db *gorm.DB) error {
	return db.AutoMigrate(&TenantInvitation{})
}

// tenantInvitationSession revalidates the live session and current membership
// inside the transaction that acts on the invitation.
func tenantInvitationSession(tx *gorm.DB, sessionHash string, now time.Time) (*User, *ManagementSession, TenantMembershipView, error) {
	user, session, err := managementSessionByHash(tx, sessionHash, now)
	if err != nil {
		return nil, nil, TenantMembershipView{}, err
	}
	member, err := tenantMembershipInDB(tx, user.ID, session.ActiveTenantID)
	if err != nil {
		return nil, nil, TenantMembershipView{}, err
	}
	if member.Version != session.MembershipVersion {
		return nil, nil, TenantMembershipView{}, ErrTenantMembershipInactive
	}
	return user, session, member, nil
}

func invitationAudit(tx *gorm.DB, invite TenantInvitation, actor *ManagementSession, action, correlationID string) error {
	event := AuditEvent{TenantID: invite.TenantID, ActorTenantID: actor.ActiveTenantID, ActorUserID: actor.UserID,
		PrincipalKind: "management_session", CorrelationID: correlationID, Action: action, ResourceType: "tenant_invitation",
		ResourceID: fmt.Sprint(invite.ID), ResultCode: "OK", Details: auditDetails(map[string]any{"recipient_user_id": invite.RecipientUserID, "role": invite.Role})}
	if err := appendAuditEventTx(tx, &event); err != nil {
		return errors.Join(ErrAuditWriteFailed, err)
	}
	return nil
}

// IssueTenantInvitation does not read the recipient's identity. The issuer
// gets the stable ID from the recipient, and gets the same response whether
// that ID identifies an existing account or not.
func (s *Store) IssueTenantInvitation(sessionHash string, recipientUserID uint, role, correlationID string) (TenantInvitation, string, error) {
	if recipientUserID == 0 || !validTenantRole(role) {
		return TenantInvitation{}, "", ErrTenantInvitationInvalid
	}
	token := auth.NewToken(32)
	if token == "" {
		return TenantInvitation{}, "", errors.New("could not generate tenant invitation")
	}
	auditChainMu.Lock()
	defer auditChainMu.Unlock()
	var invite TenantInvitation
	err := s.db.Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		issuer, session, member, err := tenantInvitationSession(tx, sessionHash, now)
		if err != nil {
			return err
		}
		if member.Role != TenantRoleAdmin {
			return ErrTenantMembershipInactive
		}
		invite = TenantInvitation{TenantID: session.ActiveTenantID, RecipientUserID: recipientUserID, IssuerUserID: issuer.ID,
			IssuerVersion: member.Version, Role: role, TokenHash: HashToken(token), ExpiresAt: now.Add(TenantInvitationLifetime)}
		if err := tx.Where("tenant_id = ? AND expires_at <= ?", invite.TenantID, now).Delete(&TenantInvitation{}).Error; err != nil {
			return err
		}
		if err := tx.Create(&invite).Error; err != nil {
			return err
		}
		return invitationAudit(tx, invite, session, "membership.invite", correlationID)
	})
	if err != nil {
		return TenantInvitation{}, "", err
	}
	return invite, token, nil
}

func (s *Store) ListTenantInvitations(sessionHash string, after uint) ([]TenantInvitation, error) {
	var invites []TenantInvitation
	err := s.reader().Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		_, session, member, err := tenantInvitationSession(tx, sessionHash, now)
		if err != nil {
			return err
		}
		if member.Role != TenantRoleAdmin {
			return ErrTenantMembershipInactive
		}
		return tx.Select("id", "tenant_id", "recipient_user_id", "role", "expires_at").
			Where("tenant_id = ? AND expires_at > ? AND id > ?", session.ActiveTenantID, now, after).
			Order("id ASC").Limit(TenantInvitationPageSize + 1).Find(&invites).Error
	})
	return invites, err
}

func (s *Store) RevokeTenantInvitation(sessionHash string, id uint, correlationID string) error {
	auditChainMu.Lock()
	defer auditChainMu.Unlock()
	return s.db.Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		_, session, member, err := tenantInvitationSession(tx, sessionHash, now)
		if err != nil {
			return err
		}
		if member.Role != TenantRoleAdmin {
			return ErrTenantMembershipInactive
		}
		var invite TenantInvitation
		if err := tx.Where("id = ? AND tenant_id = ? AND expires_at > ?", id, session.ActiveTenantID, now).First(&invite).Error; err != nil {
			return sessionLookupError(err)
		}
		if err := deleteTenantInvitation(tx, invite.ID); err != nil {
			return err
		}
		return invitationAudit(tx, invite, session, "membership.invitation.revoke", correlationID)
	})
}

// AcceptTenantInvitation keeps the current session scoped to the recipient's
// current tenant. The new membership is used only after an explicit switch.
func (s *Store) AcceptTenantInvitation(sessionHash, token, correlationID string) (TenantMembershipView, error) {
	if token == "" {
		return TenantMembershipView{}, ErrTenantInvitationInvalid
	}
	auditChainMu.Lock()
	defer auditChainMu.Unlock()
	var out TenantMembershipView
	err := s.db.Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		recipient, session, _, err := tenantInvitationSession(tx, sessionHash, now)
		if err != nil {
			return err
		}
		var invite TenantInvitation
		if err := tx.Where("token_hash = ? AND recipient_user_id = ? AND expires_at > ?", HashToken(token), recipient.ID, now).First(&invite).Error; err != nil {
			return sessionLookupError(err)
		}
		issuer, err := tenantMembershipInDB(tx, invite.IssuerUserID, invite.TenantID)
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrTenantMembershipInactive) || errors.Is(err, ErrTenantSuspended) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if issuer.Role != TenantRoleAdmin || issuer.Version != invite.IssuerVersion {
			return ErrNotFound
		}
		row := TenantMembership{TenantID: invite.TenantID, UserID: recipient.ID, Role: invite.Role, Status: MembershipStatusActive, Version: 1}
		created := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "tenant_id"}, {Name: "user_id"}}, DoNothing: true}).Create(&row)
		if created.Error != nil {
			return created.Error
		}
		if created.RowsAffected != 1 {
			return ErrTenantMemberExists
		}
		if err := deleteTenantInvitation(tx, invite.ID); err != nil {
			return err
		}
		out, err = tenantMembershipInDB(tx, recipient.ID, invite.TenantID)
		if err != nil {
			return err
		}
		return invitationAudit(tx, invite, session, "membership.invitation.accept", correlationID)
	})
	if err != nil {
		return TenantMembershipView{}, err
	}
	return out, nil
}

func deleteTenantInvitation(tx *gorm.DB, id uint) error {
	deleted := tx.Delete(&TenantInvitation{}, id)
	if deleted.Error != nil {
		return deleted.Error
	}
	if deleted.RowsAffected != 1 {
		return ErrNotFound
	}
	return nil
}
