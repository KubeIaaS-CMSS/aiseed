package store

import (
	"errors"
	"testing"
	"time"
)

func TestTenantSessionCreationNeverCreatesMemberships(t *testing.T) {
	for _, state := range []string{"unassigned", "membership_suspended", "tenant_suspended", "sole_other_tenant", "multiple_tenants"} {
		t.Run(state, func(t *testing.T) {
			st := newTestStore(t)
			user := User{Username: "session-account", PasswordHash: "password-snapshot", Role: "admin"}
			if err := st.DB().Create(&user).Error; err != nil {
				t.Fatal(err)
			}
			tenant := Tenant{Slug: "session-tenant", Name: "Session tenant", Status: TenantStatusActive}
			if state == "tenant_suspended" {
				tenant.Status = TenantStatusSuspended
			}
			if err := st.DB().Create(&tenant).Error; err != nil {
				t.Fatal(err)
			}
			if state != "unassigned" {
				membership := TenantMembership{TenantID: tenant.ID, UserID: user.ID, Role: TenantRoleViewer, Status: MembershipStatusActive, Version: 7}
				if state == "membership_suspended" {
					membership.Status = MembershipStatusSuspended
				}
				if err := st.DB().Create(&membership).Error; err != nil {
					t.Fatal(err)
				}
			}
			if state == "multiple_tenants" {
				var initial Tenant
				if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&initial).Error; err != nil {
					t.Fatal(err)
				}
				if err := st.DB().Create(&TenantMembership{TenantID: initial.ID, UserID: user.ID, Role: TenantRoleViewer, Status: MembershipStatusActive, Version: 1}).Error; err != nil {
					t.Fatal(err)
				}
			}
			var before int64
			if err := st.DB().Model(&TenantMembership{}).Where("user_id = ?", user.ID).Count(&before).Error; err != nil {
				t.Fatal(err)
			}
			raw, session, err := st.CreateManagementSession(&user, time.Hour, 24*time.Hour)
			switch state {
			case "unassigned", "membership_suspended", "tenant_suspended":
				if !errors.Is(err, ErrTenantMembershipRequired) || raw != "" || session != nil {
					t.Errorf("unavailable membership created session: credential=%t session=%+v err=%v", raw != "", session, err)
				}
			case "sole_other_tenant":
				if err != nil || session == nil || session.ActiveTenantID != tenant.ID || session.MembershipVersion != 7 {
					t.Errorf("sole membership not selected: session=%+v err=%v", session, err)
				}
			case "multiple_tenants":
				if err != nil || session == nil || session.ActiveTenantID != 0 || session.MembershipVersion != 0 {
					t.Errorf("multiple memberships silently selected: session=%+v err=%v", session, err)
				}
			}
			var after int64
			if err := st.DB().Model(&TenantMembership{}).Where("user_id = ?", user.ID).Count(&after).Error; err != nil || after != before {
				t.Fatalf("session creation changed memberships: before=%d after=%d err=%v", before, after, err)
			}
		})
	}
}

func TestTenantSessionWithoutSelectionRequiresMultipleActiveMemberships(t *testing.T) {
	st := newTestStore(t)
	user := User{Username: "selection-account", PasswordHash: "password-snapshot", Role: "user"}
	if err := st.DB().Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	if raw, session, err := st.CreateManagementSessionForTenant(&user, 0, 0, time.Hour, time.Hour); !errors.Is(err, ErrTenantMembershipRequired) || raw != "" || session != nil {
		t.Fatalf("unassigned account obtained selection session: credential=%t session=%+v err=%v", raw != "", session, err)
	}
	var initial Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&initial).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Create(&TenantMembership{TenantID: initial.ID, UserID: user.ID, Role: TenantRoleViewer, Status: MembershipStatusActive, Version: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if raw, session, err := st.CreateManagementSessionForTenant(&user, 0, 0, time.Hour, time.Hour); !errors.Is(err, ErrTenantContextRequired) || raw != "" || session != nil {
		t.Fatalf("single membership bypassed explicit tenant scope: credential=%t session=%+v err=%v", raw != "", session, err)
	}
	second := Tenant{Slug: "selection-second", Name: "Second", Status: TenantStatusActive}
	if err := st.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Create(&TenantMembership{TenantID: second.ID, UserID: user.ID, Role: TenantRoleViewer, Status: MembershipStatusActive, Version: 2}).Error; err != nil {
		t.Fatal(err)
	}
	if raw, session, err := st.CreateManagementSessionForTenant(&user, 0, 2, time.Hour, time.Hour); !errors.Is(err, ErrTenantContextRequired) || raw != "" || session != nil {
		t.Fatalf("selection session accepted a membership version without tenant: credential=%t session=%+v err=%v", raw != "", session, err)
	}
	_, session, err := st.CreateManagementSessionForTenant(&user, 0, 0, time.Hour, time.Hour)
	if err != nil || session.ActiveTenantID != 0 || session.MembershipVersion != 0 {
		t.Fatalf("valid selection session rejected: session=%+v err=%v", session, err)
	}
}

func TestTenantSessionPropagatesMembershipReadFailure(t *testing.T) {
	st := newTestStore(t)
	user := User{Username: "membership-read-failure", PasswordHash: "password-snapshot", Role: "user"}
	if err := st.DB().Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Migrator().DropTable(&TenantMembership{}); err != nil {
		t.Fatal(err)
	}
	if raw, session, err := st.CreateManagementSession(&user, time.Hour, time.Hour); err == nil || raw != "" || session != nil {
		t.Fatalf("membership read error became an unscoped session: credential=%t session=%+v err=%v", raw != "", session, err)
	}
	var count int64
	if err := st.DB().Model(&ManagementSession{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("failed login left a session: count=%d err=%v", count, err)
	}
}
