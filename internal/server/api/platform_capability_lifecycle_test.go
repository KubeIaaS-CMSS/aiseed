package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestPlatformCapabilityResponseAndIssuanceAudit(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	before := time.Now().UTC()
	res := rig.do(rig.session, http.MethodPost, "/api/v1/platform/capabilities", `{"action":"tenant.catalog.read","target_tenant_id":0,"reason":"capacity review"}`)
	if res.Code != http.StatusCreated || res.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("issuance=%d %s", res.Code, res.Body)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(res.Body.Bytes(), &fields); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	if !reflect.DeepEqual(keys, []string{"action", "capability", "expires_at", "target_tenant_id"}) || string(fields["action"]) != `"tenant.catalog.read"` || string(fields["target_tenant_id"]) != "0" {
		t.Fatalf("unexpected wire fields=%v", keys)
	}
	var proof string
	var expires time.Time
	if json.Unmarshal(fields["capability"], &proof) != nil || !strings.HasPrefix(proof, "apc1.") || json.Unmarshal(fields["expires_at"], &expires) != nil || !expires.After(before) || expires.After(time.Now().UTC().Add(auth.PlatformCapabilityLifetime)) {
		t.Fatal("invalid proof wire or expiry")
	}
	var event store.AuditEvent
	if err := rig.st.DB().Where("action = ?", "platform.capability.issue").First(&event).Error; err != nil || event.Reason != "capacity review" || event.CorrelationID == "" {
		t.Fatalf("issuance audit missing: err=%v", err)
	}
	if strings.Contains(event.Details, proof) {
		t.Fatal("capability leaked into audit details")
	}
}

func TestPlatformCapabilityIsNotReturnedWhenAuditFails(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	if err := rig.st.DB().Callback().Create().Before("gorm:create").Register("test:deny_capability_audit", func(tx *gorm.DB) {
		if tx.Statement.Table == "audit_events" {
			tx.AddError(errors.New("injected audit failure"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	res := rig.do(rig.session, http.MethodPost, "/api/v1/platform/capabilities", `{"action":"tenant.catalog.read","reason":"review"}`)
	if res.Code != http.StatusServiceUnavailable || strings.Contains(res.Body.String(), "apc1.") || strings.Contains(res.Body.String(), `"capability":`) {
		t.Fatalf("unaudited proof issued: status=%d", res.Code)
	}
}

func TestPlatformCapabilityCannotSurviveTenantSwitchOrMembershipChange(t *testing.T) {
	for _, change := range []string{"tenant_switch", "membership_version"} {
		t.Run(change, func(t *testing.T) {
			rig := newTokenRig(t)
			t.Cleanup(func() { _ = rig.st.Close() })
			proof := platformTestCapability(t, rig.h, rig.session, auth.PlatformTenantCatalog, 0, "review")
			session := rig.session
			if change == "tenant_switch" {
				var user store.User
				if err := rig.st.DB().Where("username = ?", "admin").First(&user).Error; err != nil {
					t.Fatal(err)
				}
				tenant, err := rig.st.CreateTenant("cap-switch", "Capability switch", user.ID, user.ID)
				if err != nil {
					t.Fatal(err)
				}
				res := rig.do(session, http.MethodPost, "/api/v1/auth/tenant/switch", fmt.Sprintf(`{"tenant_id":%d}`, tenant.ID))
				var out struct {
					Token string `json:"token"`
				}
				if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil || res.Code != http.StatusOK || out.Token == "" {
					t.Fatalf("switch=%d %s err=%v", res.Code, res.Body, err)
				}
				session = out.Token
			} else {
				var membership store.TenantMembership
				if err := rig.st.DB().Where("tenant_id = ?", 1).First(&membership).Error; err != nil {
					t.Fatal(err)
				}
				if _, err := rig.st.UpdateTenantMember(1, membership.UserID, membership.Role, membership.Status, membership.UserID); err != nil {
					t.Fatal(err)
				}
			}
			res := platformTestRequest(rig.h, session, proof, http.MethodGet, "/api/v1/platform/tenants", "", "review")
			want := http.StatusForbidden
			if change == "membership_version" {
				want = http.StatusUnauthorized
			}
			if res.Code != want {
				t.Fatalf("stale proof accepted: status=%d want=%d body=%s", res.Code, want, res.Body)
			}
			var count int64
			if err := rig.st.DB().Model(&store.AuditEvent{}).Where("action = ?", "platform.tenant.list").Count(&count).Error; err != nil || count != 0 {
				t.Fatalf("denied request reached catalog: count=%d err=%v", count, err)
			}
		})
	}
}
