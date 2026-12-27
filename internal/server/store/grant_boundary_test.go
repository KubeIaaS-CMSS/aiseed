package store

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestGrantOperationsRequireTenantContext(t *testing.T) {
	st := newTestStore(t)
	checks := map[string]func() error{
		"list":   func() error { _, err := st.ListTenantResourceGrants(0, ResourceTypeNode); return err },
		"revoke": func() error { return st.RevokeTenantResource(0, 1, ResourceTypeNode) },
		"check": func() error {
			_, err := st.TenantHasResourceAction(0, ResourceTypeNode, 1, GrantActionUse, time.Now())
			return err
		},
		"narrow": func() error {
			_, err := st.NarrowTenantResourceGrant(0, 1, 1, ResourceTypeNode, []string{GrantActionRead})
			return err
		},
		"project": func() error { return st.filterTenantCards(nil, nil, 0, GrantActionRead) },
	}
	for name, check := range checks {
		t.Run(name, func(t *testing.T) {
			if err := check(); !errors.Is(err, ErrTenantContextRequired) {
				t.Fatalf("zero tenant error = %v", err)
			}
		})
	}
}

func TestTenantNarrowGrantPreservesValidityAndAuditAtomicity(t *testing.T) {
	st := newTestStore(t)
	tenantID := requirementTestTenant(t, st)
	from, until := time.Now().UTC().Add(-time.Hour), time.Now().UTC().Add(time.Hour)
	grant, err := st.GrantTenantResource(tenantID, 42, 1, ResourceTypeNode, []string{GrantActionRead, GrantActionUse}, from, &until)
	if err != nil {
		t.Fatal(err)
	}
	cleanup := injectAuditCreateFailure(t, st)
	if _, err := st.NarrowTenantResourceGrant(tenantID, 42, 2, ResourceTypeNode, []string{GrantActionRead}); err == nil {
		t.Fatal("grant committed despite audit failure")
	}
	cleanup()
	var saved TenantResourceGrant
	if err := st.DB().First(&saved, grant.ID).Error; err != nil {
		t.Fatal(err)
	}
	if saved.Version != grant.Version || saved.Actions != grant.Actions {
		t.Fatalf("failed narrowing changed grant: %+v", saved)
	}
	narrow, err := st.NarrowTenantResourceGrant(tenantID, 42, 2, ResourceTypeNode, []string{GrantActionRead})
	if err != nil {
		t.Fatal(err)
	}
	if narrow.ID != grant.ID || narrow.Version != grant.Version+1 || !narrow.ValidFrom.Equal(from) || narrow.ValidUntil == nil || !narrow.ValidUntil.Equal(until) {
		t.Fatalf("narrowing changed authorization lifetime: %+v", narrow)
	}
	if _, err := st.NarrowTenantResourceGrant(tenantID, 42, 2, ResourceTypeNode, []string{GrantActionUse}); !errors.Is(err, ErrGrantScopeExpansion) {
		t.Fatalf("re-expanding narrowed grant error=%v", err)
	}
	if err := st.VerifyAuditChain(); err != nil {
		t.Fatal(err)
	}
}

func TestPlatformGrantRollsBackBothAuditsAndRetries(t *testing.T) {
	st := newTestStore(t)
	tenantID := requirementTestTenant(t, st)
	node, err := st.RegisterNode("platform-grant-atomic", "hash", "Target")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Exec(`CREATE TEMP TRIGGER reject_platform_grant_audit BEFORE INSERT ON audit_events WHEN NEW.action = 'platform.grant.upsert' BEGIN SELECT RAISE(ABORT, 'injected platform grant audit failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	event := AuditEvent{ActorUserID: 1, ActorTenantID: tenantID, Reason: "allocate capacity", CorrelationID: "grant-atomic-test"}
	if _, err := st.GrantPlatformTenantResource(tenantID, node.ID, ResourceTypeNode, []string{GrantActionUse}, event); err == nil {
		t.Fatal("platform grant committed without platform audit")
	}
	var count int64
	if err := st.DB().Model(&TenantResourceGrant{}).Where("resource_type = ? AND resource_id = ?", ResourceTypeNode, node.ID).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("grant survived audit failure: count=%d err=%v", count, err)
	}
	if err := st.DB().Model(&AuditEvent{}).Where("resource_type = ? AND resource_id = ? AND action IN ?", ResourceTypeNode, fmt.Sprint(node.ID), []string{"grant.upsert", "platform.grant.upsert"}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("partial success audit survived rollback: count=%d err=%v", count, err)
	}
	if err := st.DB().Exec("DROP TRIGGER reject_platform_grant_audit").Error; err != nil {
		t.Fatal(err)
	}
	grant, err := st.GrantPlatformTenantResource(tenantID, node.ID, ResourceTypeNode, []string{GrantActionUse}, event)
	if err != nil || grant.Version != 1 {
		t.Fatalf("grant retry=%+v err=%v", grant, err)
	}
	if err := st.VerifyAuditChain(); err != nil {
		t.Fatal(err)
	}
}
