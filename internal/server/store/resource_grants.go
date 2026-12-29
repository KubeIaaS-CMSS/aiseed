package store

import (
	"errors"
	"fmt"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/auth"
	"gorm.io/gorm"
)

var ErrGrantNotFound = errors.New("resource grant not found")
var ErrGrantScopeExpansion = errors.New("resource grant exceeds the tenant's current authorization")

func normalizeGrantActions(actions []string) ([]string, error) {
	seen := make(map[string]struct{}, len(actions))
	out := make([]string, 0, len(actions))
	for _, action := range actions {
		switch action {
		case GrantActionRead, GrantActionUse, GrantActionManage, GrantActionTerminal:
		default:
			return nil, errors.New("unknown resource grant action")
		}
		if _, ok := seen[action]; ok {
			continue
		}
		seen[action] = struct{}{}
		out = append(out, action)
	}
	if len(out) == 0 {
		return nil, errors.New("resource grant needs at least one action")
	}
	return out, nil
}

func grantHasAction(actions ResourceGrantActions, action string) bool {
	switch action {
	case GrantActionRead:
		return actions.Read
	case GrantActionUse:
		return actions.Use
	case GrantActionManage:
		return actions.Manage
	case GrantActionTerminal:
		return actions.Terminal
	default:
		return false
	}
}

func grantAllowsAction(raw ResourceGrantActions, action string) bool {
	if grantHasAction(raw, action) {
		return true
	}
	// A stronger grant includes the read/use capabilities callers need for a
	// resource projection. This keeps grant definitions small while preserving
	// the action boundary at the call site.
	switch action {
	case GrantActionRead:
		return grantHasAction(raw, GrantActionUse) || grantHasAction(raw, GrantActionManage)
	case GrantActionUse:
		return grantHasAction(raw, GrantActionManage)
	default:
		return false
	}
}

// NarrowActions projects the effective upper bound for a tenant admin's grant
// editor. Mutation still rechecks current authorization in its transaction.
func (g TenantResourceGrant) NarrowActions(now time.Time) []string {
	allowed := []string{}
	if g.Status != GrantStatusActive || g.ValidFrom.After(now) || g.ValidUntil != nil && !g.ValidUntil.After(now) {
		return allowed
	}
	for _, action := range []string{GrantActionRead, GrantActionUse, GrantActionManage, GrantActionTerminal} {
		if grantAllowsAction(g.Actions, action) {
			allowed = append(allowed, action)
		}
	}
	return allowed
}

// applyTenantGPUGrants projects platform GPU rows onto a tenant's node view.
// A node grant is the baseline permission for all of its usable cards. If the
// tenant has one or more explicit GPU grants on a node, those grants narrow the
// view to the granted cards. GPU grants are therefore an optional sub-scope,
// never a way around the node grant.
func (s *Store) applyTenantGPUGrants(nodes []Node, tenantID uint, action string) error {
	if tenantID == 0 {
		return ErrTenantContextRequired
	}
	if len(nodes) == 0 {
		return nil
	}
	var nodeIDs []uint
	for i := range nodes {
		nodeIDs = append(nodeIDs, nodes[i].ID)
	}
	var cards []GPU
	if err := s.reader().Where("node_id IN ?", nodeIDs).Find(&cards).Error; err != nil {
		return err
	}
	return s.filterTenantCards(nodes, cards, tenantID, action)
}

func (s *Store) filterTenantCards(nodes []Node, cards []GPU, tenantID uint, action string) error {
	if tenantID == 0 {
		return ErrTenantContextRequired
	}
	if len(cards) == 0 {
		return nil
	}
	cardIDs := make([]uint, 0, len(cards))
	cardNode := make(map[uint]uint, len(cards))
	for _, card := range cards {
		cardIDs = append(cardIDs, card.ID)
		cardNode[card.ID] = card.NodeID
	}
	var grants []TenantResourceGrant
	now := time.Now().UTC()
	if err := s.reader().Where("tenant_id = ? AND resource_type = ? AND resource_id IN ?", tenantID, ResourceTypeGPU, cardIDs).Find(&grants).Error; err != nil {
		return err
	}
	if len(grants) == 0 {
		return nil
	}
	allowed := make(map[uint]map[uint]bool)
	for _, grant := range grants {
		if grant.Status != GrantStatusActive || grant.ValidFrom.After(now) || (grant.ValidUntil != nil && !grant.ValidUntil.After(now)) {
			continue
		}
		if !grantAllowsAction(grant.Actions, action) {
			continue
		}
		nodeID := cardNode[grant.ResourceID]
		if allowed[nodeID] == nil {
			allowed[nodeID] = make(map[uint]bool)
		}
		allowed[nodeID][grant.ResourceID] = true
	}
	// The presence of any explicit grant on a node activates the narrow scope,
	// even if the grant does not authorize this action. That prevents a read or
	// use request from falling back to all cards after a grant is revoked.
	explicit := make(map[uint]bool)
	for _, grant := range grants {
		explicit[cardNode[grant.ResourceID]] = true
	}
	for i := range nodes {
		if !explicit[nodes[i].ID] {
			continue
		}
		filtered := nodes[i].GPUs[:0]
		for _, card := range nodes[i].GPUs {
			if allowed[nodes[i].ID][card.ID] {
				filtered = append(filtered, card)
			}
		}
		nodes[i].GPUs = filtered
		nodes[i].GPUCount = len(nodes[i].OwnedGPUs())
	}
	return nil
}

// NodeWithGPUsForTenant loads a node only when the tenant has the requested
// node action, then applies any explicit GPU sub-scope for that tenant.
func (s *Store) NodeWithGPUsForTenant(uuid string, tenantID uint, action string) (*Node, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	node, err := s.NodeWithGPUs(uuid)
	if err != nil {
		return node, err
	}
	ok, err := s.TenantHasResourceAction(tenantID, ResourceTypeNode, node.ID, action, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrNotFound
	}
	rows := []Node{*node}
	if err := s.applyTenantGPUGrants(rows, tenantID, action); err != nil {
		return nil, err
	}
	return &rows[0], nil
}

// GrantTenantResource creates or replaces an active grant for one tenant and
// platform resource. Re-granting increments the version so cached scheduling
// decisions cannot survive a permission change.
func (s *Store) GrantTenantResource(tenantID, resourceID, createdBy uint, resourceType string, actions []string, validFrom time.Time, validUntil *time.Time) (*TenantResourceGrant, error) {
	return s.grantTenantResource(tenantID, resourceID, createdBy, resourceType, actions, validFrom, validUntil, false, nil, nil)
}

// NarrowTenantResourceGrant lets a tenant administrator reduce an existing
// authorization. It cannot add resources, revive grants or extend validity.
func (s *Store) NarrowTenantResourceGrant(tenantID, resourceID, createdBy uint, resourceType string, actions []string) (*TenantResourceGrant, error) {
	return s.grantTenantResource(tenantID, resourceID, createdBy, resourceType, actions, time.Time{}, nil, true, nil, nil)
}

type tenantGrantActor struct {
	principal     auth.Principal
	correlationID string
}

func (actor *tenantGrantActor) recheck(tx *gorm.DB, tenantID uint) error {
	if actor == nil {
		return nil
	}
	p := actor.principal
	if p.TenantID != tenantID || p.UserID == 0 || p.MembershipVersion == 0 {
		return ErrTenantMembershipInactive
	}
	member, err := tenantMembershipInDB(tx, p.UserID, tenantID)
	if errors.Is(err, ErrNotFound) {
		return ErrTenantMembershipInactive
	}
	if err != nil {
		return err
	}
	if member.Role != TenantRoleAdmin || member.Version != p.MembershipVersion {
		return ErrTenantMembershipInactive
	}
	return nil
}

func (actor *tenantGrantActor) attribute(event *AuditEvent) {
	if actor != nil {
		event.ActorUserID = actor.principal.UserID
		event.PrincipalKind = actor.principal.CredentialKind
		event.CorrelationID = actor.correlationID
	}
}

func (s *Store) NarrowTenantResourceGrantAs(p auth.Principal, resourceID uint, resourceType string, actions []string, correlationID string) (*TenantResourceGrant, error) {
	return s.grantTenantResource(p.TenantID, resourceID, p.UserID, resourceType, actions, time.Time{}, nil, true, nil, &tenantGrantActor{p, correlationID})
}

func (s *Store) grantTenantResource(tenantID, resourceID, createdBy uint, resourceType string, actions []string, validFrom time.Time, validUntil *time.Time, narrow bool, platformEvent *AuditEvent, actor *tenantGrantActor) (*TenantResourceGrant, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	if resourceID == 0 || resourceType == "" {
		return nil, errors.New("tenant, resource type and resource are required")
	}
	normalized, err := normalizeGrantActions(actions)
	if err != nil {
		return nil, err
	}
	if validFrom.IsZero() {
		validFrom = time.Now().UTC()
	}
	var declared ResourceGrantActions
	for _, action := range normalized {
		switch action {
		case GrantActionRead:
			declared.Read = true
		case GrantActionUse:
			declared.Use = true
		case GrantActionManage:
			declared.Manage = true
		case GrantActionTerminal:
			declared.Terminal = true
		}
	}
	var out TenantResourceGrant
	auditChainMu.Lock()
	defer auditChainMu.Unlock()
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := actor.recheck(tx, tenantID); err != nil {
			return err
		}
		if platformEvent != nil {
			if err := validatePlatformGrantTarget(tx, tenantID, resourceType, resourceID); err != nil {
				return err
			}
		}
		var current TenantResourceGrant
		q := tx.Where("tenant_id = ? AND resource_type = ? AND resource_id = ? AND status = ?", tenantID, resourceType, resourceID, GrantStatusActive).First(&current)
		if narrow {
			now := time.Now().UTC()
			if errors.Is(q.Error, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			if q.Error != nil {
				return q.Error
			}
			if current.ValidFrom.After(now) || current.ValidUntil != nil && !current.ValidUntil.After(now) {
				return ErrNotFound
			}
			for _, action := range normalized {
				if !grantAllowsAction(current.Actions, action) {
					return ErrGrantScopeExpansion
				}
			}
			validFrom, validUntil = current.ValidFrom, current.ValidUntil
		}
		appendGrantAudit := func() error {
			event := AuditEvent{TenantID: tenantID, ActorTenantID: tenantID, ActorUserID: createdBy,
				Action: "grant.upsert", ResourceType: resourceType, ResourceID: fmt.Sprint(resourceID), ResultCode: "OK",
				Details: auditDetails(map[string]any{"actions": normalized, "version": out.Version})}
			if platformEvent != nil {
				event.ActorTenantID, event.PrincipalKind = platformEvent.ActorTenantID, platformEvent.PrincipalKind
				event.CorrelationID = platformEvent.CorrelationID
			} else {
				actor.attribute(&event)
			}
			if err := appendAuditEventTx(tx, &event); err != nil {
				return errors.Join(ErrAuditWriteFailed, err)
			}
			return appendAuditEventTx(tx, platformEvent)
		}
		if errors.Is(q.Error, gorm.ErrRecordNotFound) {
			out = TenantResourceGrant{TenantID: tenantID, ResourceType: resourceType, ResourceID: resourceID, Actions: declared, Status: GrantStatusActive, ValidFrom: validFrom, ValidUntil: validUntil, CreatedBy: createdBy, Version: 1}
			if err := tx.Create(&out).Error; err != nil {
				return err
			}
			return appendGrantAudit()
		}
		if q.Error != nil {
			return q.Error
		}
		out = current
		out.Actions, out.ValidFrom, out.ValidUntil, out.CreatedBy = declared, validFrom, validUntil, createdBy
		out.Version++
		if err := tx.Model(&current).Updates(map[string]any{"action_read": declared.Read, "action_use": declared.Use, "action_manage": declared.Manage, "action_terminal": declared.Terminal, "valid_from": out.ValidFrom, "valid_until": out.ValidUntil, "created_by": out.CreatedBy, "version": out.Version, "updated_at": time.Now().UTC()}).Error; err != nil {
			return err
		}
		return appendGrantAudit()
	})
	if err != nil {
		return nil, err
	}
	s.publishGrantChange(tenantID)
	return &out, nil
}

// RevokeTenantResource removes all active permission for one tenant/resource.
func (s *Store) RevokeTenantResource(tenantID, resourceID uint, resourceType string) error {
	return s.revokeTenantResource(tenantID, resourceID, resourceType, nil)
}

func (s *Store) RevokeTenantResourceAs(p auth.Principal, resourceID uint, resourceType, correlationID string) error {
	return s.revokeTenantResource(p.TenantID, resourceID, resourceType, &tenantGrantActor{p, correlationID})
}

func (s *Store) revokeTenantResource(tenantID, resourceID uint, resourceType string, actor *tenantGrantActor) error {
	if tenantID == 0 {
		return ErrTenantContextRequired
	}
	now := time.Now().UTC()
	var affected grantDrainChanges
	auditChainMu.Lock()
	defer auditChainMu.Unlock()
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := actor.recheck(tx, tenantID); err != nil {
			return err
		}
		result := tx.Model(&TenantResourceGrant{}).
			Where("tenant_id = ? AND resource_type = ? AND resource_id = ? AND status = ?", tenantID, resourceType, resourceID, GrantStatusActive).
			Updates(map[string]any{"status": GrantStatusRevoked, "revoked_at": now, "version": gorm.Expr("version + 1"), "updated_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrGrantNotFound
		}
		var err error
		affected, err = markGrantDrainTx(tx, tenantID, resourceType, resourceID, now)
		if err != nil {
			return err
		}
		event := AuditEvent{TenantID: tenantID, ActorTenantID: tenantID, Action: "grant.revoke", ResourceType: resourceType, ResourceID: fmt.Sprint(resourceID), ResultCode: "OK"}
		actor.attribute(&event)
		if err := appendAuditEventTx(tx, &event); err != nil {
			return errors.Join(ErrAuditWriteFailed, err)
		}
		return nil
	})
	if err == nil {
		s.announceTransition(affected.instances, proto.InstDraining, GrantDrainMessage)
		s.announceTransition(affected.removing, proto.InstRemoving, GrantDrainMessage)
		for _, id := range affected.deployments {
			s.Bus.PublishChange("deployment", uintKey(id), "grant-revoked")
		}
		s.publishGrantChange(tenantID)
	}
	return err
}

func (s *Store) publishGrantChange(tenantID uint) {
	if s.Bus != nil {
		s.Bus.PublishChange("tenant-grant", uintKey(tenantID), "updated")
	}
}

// GrantRevision changes on every grant write (revocation preserves the row)
// and whenever a validity boundary passes, even without a bus notification.
type GrantRevision struct {
	Versions uint64
	Started  int64
	Ended    int64
}

func (s *Store) TenantGrantRevision(tenantID uint) (GrantRevision, error) {
	if tenantID == 0 {
		return GrantRevision{}, ErrTenantContextRequired
	}
	now := time.Now().UTC()
	var rev GrantRevision
	err := s.reader().Model(&TenantResourceGrant{}).Where("tenant_id = ?", tenantID).
		Select("COALESCE(SUM(version),0) AS versions, COUNT(CASE WHEN valid_from <= ? THEN 1 END) AS started, COUNT(CASE WHEN valid_until <= ? THEN 1 END) AS ended", now, now).Scan(&rev).Error
	return rev, err
}

// ListTenantResourceGrants returns active grants for one tenant/resource type.
func (s *Store) ListTenantResourceGrants(tenantID uint, resourceType string) ([]TenantResourceGrant, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var rows []TenantResourceGrant
	query := s.reader().Where("tenant_id = ? AND status = ?", tenantID, GrantStatusActive)
	if resourceType != "" {
		query = query.Where("resource_type = ?", resourceType)
	}
	err := query.Order("resource_id asc, id asc").Find(&rows).Error
	return rows, err
}

// TenantHasResourceAction verifies a currently valid grant. An expired grant
// is not treated as active and is never refreshed by a read.
func (s *Store) TenantHasResourceAction(tenantID uint, resourceType string, resourceID uint, action string, now time.Time) (bool, error) {
	if tenantID == 0 {
		return false, ErrTenantContextRequired
	}
	var row TenantResourceGrant
	err := s.reader().Where("tenant_id = ? AND resource_type = ? AND resource_id = ? AND status = ? AND valid_from <= ? AND (valid_until IS NULL OR valid_until > ?)", tenantID, resourceType, resourceID, GrantStatusActive, now, now).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return grantAllowsAction(row.Actions, action), nil
}
