package store

import (
	"errors"
	"testing"
	"time"
)

func TestTerminalSessionsStayScopedToAdmissionTenant(t *testing.T) {
	st := newTestStore(t)
	var first Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&first).Error; err != nil {
		t.Fatal(err)
	}
	second := Tenant{Slug: "terminal-second", Name: "Second", Status: TenantStatusActive}
	if err := st.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	if err := st.DB().Create(&TerminalSession{TenantID: first.ID, Username: "one", NodeUUID: "n1", StartedAt: at}).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Create(&TerminalSession{TenantID: second.ID, Username: "two", NodeUUID: "n1", StartedAt: at.Add(time.Second)}).Error; err != nil {
		t.Fatal(err)
	}
	rows, err := st.TerminalSessionsForTenant(first.ID, 100)
	if err != nil || len(rows) != 1 || rows[0].TenantID != first.ID || rows[0].Username != "one" {
		t.Fatalf("first tenant sessions=%+v err=%v", rows, err)
	}
	rows, err = st.TerminalSessionsForTenant(second.ID, 100)
	if err != nil || len(rows) != 1 || rows[0].TenantID != second.ID || rows[0].Username != "two" {
		t.Fatalf("second tenant sessions=%+v err=%v", rows, err)
	}
}

func TestTerminalTenantInitializationRejectsUnassignedSessions(t *testing.T) {
	st := newTestStore(t)
	legacy := TerminalSession{TenantID: 0, Username: "legacy", NodeUUID: "n1", StartedAt: time.Now().UTC()}
	if err := st.DB().Create(&legacy).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateTerminalTenantScope(st.DB()); !errors.Is(err, ErrTenantContextRequired) {
		t.Fatalf("unassigned terminal accepted: %v", err)
	}
	var got TerminalSession
	if err := st.DB().First(&got, legacy.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.TenantID != 0 {
		t.Fatalf("unassigned terminal adopted by tenant %d", got.TenantID)
	}
}
