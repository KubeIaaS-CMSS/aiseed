package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestPlatformTenantCreationRejectsUnknownOwner(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	const reason = "tenant owner review"
	proof := platformTestCapability(t, rig.h, rig.session, auth.PlatformTenantCreate, 0, reason)
	res := platformTestRequest(rig.h, rig.session, proof, http.MethodPost, "/api/v1/platform/tenants",
		`{"slug":"unowned-research","name":"Unowned research","owner_user_id":4242}`, reason)
	if res.Code != http.StatusNotFound || res.Body.String() != "{\"code\":\"TENANT_RESOURCE_NOT_FOUND\",\"error\":\"tenant resource not found\"}\n" {
		t.Fatalf("unknown owner status=%d body=%s", res.Code, res.Body)
	}
	for _, check := range []struct {
		model any
		where string
		arg   any
	}{
		{&store.Tenant{}, "slug = ?", "unowned-research"},
		{&store.TenantMembership{}, "user_id = ?", 4242},
		{&store.AuditEvent{}, "action = ?", "platform.tenant.create"},
	} {
		var count int64
		if err := rig.st.DB().Model(check.model).Where(check.where, check.arg).Count(&count).Error; err != nil || count != 0 {
			t.Errorf("unknown owner left %T rows=%d err=%v", check.model, count, err)
		}
	}
}

func TestPlatformTenantMutationsRollBackWhenEitherAuditFails(t *testing.T) {
	for _, operation := range []string{"create", "status"} {
		for _, auditKind := range []string{"tenant_summary", "independent_platform"} {
			t.Run(operation+"/"+auditKind, func(t *testing.T) {
				rig := newTokenRig(t)
				t.Cleanup(func() { _ = rig.st.Close() })
				var actor store.User
				if err := rig.st.DB().Where("username = ?", "admin").First(&actor).Error; err != nil {
					t.Fatal(err)
				}
				target, err := rig.st.CreateTenant("atomic-target", "Atomic target", actor.ID, actor.ID)
				if err != nil {
					t.Fatal(err)
				}
				_, targetSession, err := rig.st.CreateManagementSessionForTenant(&actor, target.ID, 1, time.Hour, time.Hour)
				if err != nil {
					t.Fatal(err)
				}
				action, method, path, body, event := auth.PlatformTenantCreate, http.MethodPost, "/api/v1/platform/tenants", `{"slug":"must-rollback","name":"Must roll back","owner_user_id":1}`, "platform.tenant.create"
				var targetID uint
				if operation == "status" {
					action, method, path, body, event = auth.PlatformTenantStatus, http.MethodPatch, fmt.Sprintf("/api/v1/platform/tenants/%d", target.ID), `{"status":"suspended"}`, "platform.tenant.status"
					targetID = target.ID
				}
				proof := platformTestCapability(t, rig.h, rig.session, action, targetID, "atomic audit review")
				if auditKind == "tenant_summary" {
					event = strings.TrimPrefix(event, "platform.")
				}
				var before int64
				if err := rig.st.DB().Model(&store.AuditEvent{}).Count(&before).Error; err != nil {
					t.Fatal(err)
				}
				if err := rig.st.DB().Callback().Create().Before("gorm:create").Register("test:fail_independent_platform_audit", func(tx *gorm.DB) {
					if audit, ok := tx.Statement.Dest.(*store.AuditEvent); ok && audit.Action == event {
						tx.AddError(errors.New("injected independent platform audit failure"))
					}
				}); err != nil {
					t.Fatal(err)
				}
				res := platformTestRequest(rig.h, rig.session, proof, method, path, body, "atomic audit review")
				if res.Code != http.StatusServiceUnavailable {
					t.Fatalf("audit failure status=%d %s", res.Code, res.Body)
				}
				var after int64
				if err := rig.st.DB().Model(&store.AuditEvent{}).Count(&after).Error; err != nil || after != before {
					t.Errorf("partially committed audit chain: before=%d after=%d err=%v", before, after, err)
				}
				if operation == "create" {
					var count int64
					if err := rig.st.DB().Model(&store.Tenant{}).Where("slug = ?", "must-rollback").Count(&count).Error; err != nil || count != 0 {
						t.Errorf("failed creation left tenant: count=%d err=%v", count, err)
					}
					if err := rig.st.DB().Model(&store.TenantMembership{}).Where("tenant_id > ?", target.ID).Count(&count).Error; err != nil || count != 0 {
						t.Errorf("failed creation left membership: count=%d err=%v", count, err)
					}
				} else {
					var current store.Tenant
					if err := rig.st.DB().First(&current, target.ID).Error; err != nil || current.Status != store.TenantStatusActive {
						t.Errorf("failed status change persisted: status=%s err=%v", current.Status, err)
					}
					var count int64
					if err := rig.st.DB().Model(&store.ManagementSession{}).Where("token_hash = ?", targetSession.TokenHash).Count(&count).Error; err != nil || count != 1 {
						t.Errorf("failed status change revoked session: count=%d err=%v", count, err)
					}
				}
			})
		}
	}
}
