package store

import (
	"errors"
	"testing"
	"time"
)

func TestAppendAuditEventRequiresReasonForCrossTenantAction(t *testing.T) {
	st := newTestStore(t)
	target := uint(2)
	err := st.AppendAuditEvent(&AuditEvent{TenantID: target, ActorTenantID: 1, TargetTenantID: &target, Action: "tenant.read", ResultCode: "OK"})
	if !errors.Is(err, ErrAuditCrossTenantReasonRequired) {
		t.Fatalf("error = %v, want cross-tenant reason error", err)
	}
	if err := st.AppendAuditEvent(&AuditEvent{TenantID: target, ActorTenantID: 1, TargetTenantID: &target, Reason: "incident review", Action: "tenant.read", ResultCode: "OK"}); err != nil {
		t.Fatal(err)
	}
}

func TestAppendAuditEventRejectsSensitiveDetails(t *testing.T) {
	st := newTestStore(t)
	for _, details := range []string{`{"token":"secret"}`, `{"prompt":"full user prompt"}`, `{"url":"https://example.invalid/?api_key=secret"}`} {
		err := st.AppendAuditEvent(&AuditEvent{TenantID: 1, Action: "test", ResultCode: "OK", Details: details})
		if !errors.Is(err, ErrAuditSensitiveDetails) {
			t.Fatalf("details %s: error = %v", details, err)
		}
	}
}

func TestAuditIntegrityChainDetectsTampering(t *testing.T) {
	st := newTestStore(t)
	for _, action := range []string{"tenant.create", "membership.add"} {
		if err := st.AppendAuditEvent(&AuditEvent{TenantID: 1, Action: action, ResultCode: "OK"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.VerifyAuditChain(); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := st.DB().Exec("UPDATE audit_events SET details = ? WHERE id = 1", `{"changed":true}`).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.VerifyAuditChain(); !errors.Is(err, ErrAuditIntegrity) {
		t.Fatalf("tampered verify = %v, want integrity error", err)
	}
}

func TestAuditReadsAreTenantScoped(t *testing.T) {
	st := newTestStore(t)
	for _, tenantID := range []uint{1, 2, 1} {
		if err := st.AppendAuditEvent(&AuditEvent{TenantID: tenantID, Action: "test", ResultCode: "OK"}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := st.ListAuditEventsForTenant(1, 100)
	if err != nil || len(rows) != 2 {
		t.Fatalf("tenant rows = %d err=%v", len(rows), err)
	}
	for _, row := range rows {
		if row.TenantID != 1 {
			t.Fatalf("cross-tenant row: %+v", row)
		}
	}
	all, err := st.ListAuditEventsPlatform(100)
	if err != nil || len(all) != 3 {
		t.Fatalf("platform rows = %d err=%v", len(all), err)
	}
}

func TestTenantAuditDoesNotExposePlatformCapabilityOrCrossTenantDetails(t *testing.T) {
	st := newTestStore(t)
	target := uint(1)
	for _, event := range []*AuditEvent{
		{TenantID: 1, ActorTenantID: 2, TargetTenantID: &target, Action: "platform.capability.issue", Reason: "private platform investigation", ResultCode: "OK"},
		{TenantID: 1, ActorTenantID: 1, Action: "grant.upsert", ResultCode: "OK"},
	} {
		if err := st.AppendAuditEvent(event); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := st.ListAuditEventsForTenant(1, 100)
	if err != nil || len(rows) != 1 || rows[0].Action != "grant.upsert" {
		t.Fatalf("ordinary tenant audit leaked platform details: %+v err=%v", rows, err)
	}
	platform, err := st.ListAuditEventsPlatformForTenant(1, 100)
	if err != nil || len(platform) != 2 {
		t.Fatalf("explicit platform audit lost evidence: %+v err=%v", platform, err)
	}
}

func TestTenantQuotaAndGrantWritesAppendAuditEvents(t *testing.T) {
	st := newTestStore(t)
	var tenant Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.SetTenantQuota(tenant.ID, QuotaInstances, 3, 7); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GrantTenantResource(tenant.ID, 11, 7, ResourceTypeNode, []string{GrantActionUse}, time.Now().UTC(), nil); err != nil {
		t.Fatal(err)
	}
	if err := st.RevokeTenantResource(tenant.ID, 11, ResourceTypeNode); err != nil {
		t.Fatal(err)
	}
	var rows []AuditEvent
	if err := st.DB().Where("tenant_id = ?", tenant.ID).Order("id asc").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0].Action != "quota.update" || rows[1].Action != "grant.upsert" || rows[2].Action != "grant.revoke" {
		t.Fatalf("audit rows=%+v", rows)
	}
	for _, row := range rows {
		if row.TenantID != tenant.ID || row.ResultCode != "OK" {
			t.Fatalf("audit scope=%+v", row)
		}
	}
}
