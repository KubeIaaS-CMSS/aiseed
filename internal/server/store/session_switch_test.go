package store

import (
	"errors"
	"testing"
	"time"
)

func TestTenantSwitchRechecksMembershipsBeforeReplacingSession(t *testing.T) {
	for _, state := range []string{"source_version", "source_suspended", "target_version", "target_suspended", "target_tenant_suspended"} {
		t.Run(state, func(t *testing.T) {
			st, user := sessionTestStore(t)
			_, source := createTestManagementSession(t, st, user)
			target := Tenant{Slug: "switch-target", Name: "Target", Status: TenantStatusActive}
			if err := st.DB().Create(&target).Error; err != nil {
				t.Fatal(err)
			}
			membership := TenantMembership{TenantID: target.ID, UserID: user.ID, Role: TenantRoleViewer, Status: MembershipStatusActive, Version: 4}
			if err := st.DB().Create(&membership).Error; err != nil {
				t.Fatal(err)
			}
			want := ErrTenantMembershipInactive
			switch state {
			case "source_version":
				if err := st.DB().Model(&TenantMembership{}).Where("tenant_id = ? AND user_id = ?", source.ActiveTenantID, user.ID).Update("version", source.MembershipVersion+1).Error; err != nil {
					t.Fatal(err)
				}
			case "source_suspended":
				if err := st.DB().Model(&TenantMembership{}).Where("tenant_id = ? AND user_id = ?", source.ActiveTenantID, user.ID).Update("status", MembershipStatusSuspended).Error; err != nil {
					t.Fatal(err)
				}
			case "target_version":
				if err := st.DB().Model(&membership).Update("version", 5).Error; err != nil {
					t.Fatal(err)
				}
			case "target_suspended":
				if err := st.DB().Model(&membership).Update("status", MembershipStatusSuspended).Error; err != nil {
					t.Fatal(err)
				}
			case "target_tenant_suspended":
				want = ErrTenantSuspended
				if err := st.DB().Model(&target).Update("status", TenantStatusSuspended).Error; err != nil {
					t.Fatal(err)
				}
			}
			if raw, session, err := st.SwitchManagementSession(source.TokenHash, target.ID, 4, time.Hour); !errors.Is(err, want) || raw != "" || session != nil {
				t.Errorf("stale membership switched tenant: credential=%t session=%+v err=%v", raw != "", session, err)
			}
			var count int64
			if err := st.DB().Model(&ManagementSession{}).Count(&count).Error; err != nil || count != 1 {
				t.Fatalf("rejected switch changed session rows: count=%d err=%v", count, err)
			}
			if _, _, err := st.ManagementSessionByHash(source.TokenHash); err != nil {
				t.Fatalf("failed switch removed source row: %v", err)
			}
		})
	}
}

func TestTenantSwitchConsumesSourceSessionOnlyOnce(t *testing.T) {
	st, user := sessionTestStore(t)
	_, source := createTestManagementSession(t, st, user)
	target := Tenant{Slug: "concurrent-switch", Name: "Target", Status: TenantStatusActive}
	if err := st.DB().Create(&target).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Create(&TenantMembership{TenantID: target.ID, UserID: user.ID, Role: TenantRoleViewer, Status: MembershipStatusActive, Version: 1}).Error; err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			_, _, err := st.SwitchManagementSession(source.TokenHash, target.ID, 1, time.Hour)
			results <- err
		}()
	}
	close(start)
	successes := 0
	for range 2 {
		err := <-results
		if err == nil {
			successes++
		} else if !errors.Is(err, ErrNotFound) {
			t.Errorf("unexpected concurrent switch error: %v", err)
		}
	}
	if successes != 1 {
		t.Errorf("one source login issued %d replacements", successes)
	}
	var rows []ManagementSession
	if err := st.DB().Find(&rows).Error; err != nil || len(rows) != 1 || rows[0].ActiveTenantID != target.ID || rows[0].TokenHash == source.TokenHash {
		t.Fatalf("concurrent replacements were not atomic: rows=%+v err=%v", rows, err)
	}
}
