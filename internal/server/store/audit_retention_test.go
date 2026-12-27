package store

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAuditRetentionSweepPrunesExpiredPrefixAndKeepsChainVerifiable(t *testing.T) {
	st := newTestStore(t)
	now := time.Date(2026, 12, 28, 1, 0, 0, 0, time.UTC)
	appendAt := func(action string, at time.Time) *AuditEvent {
		ev := &AuditEvent{TenantID: 1, ActorTenantID: 1, Action: action, ResourceType: "test", ResourceID: "x", ResultCode: "OK", CreatedAt: at}
		if err := st.AppendAuditEvent(ev); err != nil {
			t.Fatal(err)
		}
		return ev
	}
	appendAt("old.one", now.AddDate(0, 0, -100))
	oldTwo := appendAt("old.two", now.AddDate(0, 0, -90))
	recent := appendAt("recent.one", now.AddDate(0, 0, -10))
	appendAt("recent.two", now.AddDate(0, 0, -5))

	// The default policy keeps events forever.
	if sweep, err := st.SweepAuditRetention(now); err != nil || sweep.Deleted != 0 || sweep.RetentionDays != 0 {
		t.Fatalf("default sweep = %+v err=%v", sweep, err)
	}
	if err := st.SetAuditRetention(-1); !errors.Is(err, ErrAuditRetentionInvalid) {
		t.Fatalf("negative retention error = %v", err)
	}
	if err := st.SetAuditRetention(MaxAuditRetentionDays + 1); !errors.Is(err, ErrAuditRetentionInvalid) {
		t.Fatalf("too long retention error = %v", err)
	}
	if err := st.SetAuditRetention(30); err != nil {
		t.Fatal(err)
	}
	if got := st.AuditRetention().RetentionDays; got != 30 {
		t.Fatalf("retention = %d", got)
	}
	sweep, err := st.SweepAuditRetention(now)
	if err != nil || sweep.Deleted != 2 || sweep.UpToID != oldTwo.ID {
		t.Fatalf("sweep = %+v err=%v, want 2 deleted up to %d", sweep, err, oldTwo.ID)
	}
	// The prune is itself an audited event in the same ledger.
	var rows []AuditEvent
	if err := st.DB().Order("id asc").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0].ID != recent.ID {
		t.Fatalf("remaining rows = %+v", rows)
	}
	prune := rows[len(rows)-1]
	if prune.Action != "audit.retention.prune" || prune.PrincipalKind != "system" || prune.TenantID != 0 ||
		!strings.Contains(prune.Details, `"deleted":2`) || !strings.Contains(prune.Details, `"retention_days":30`) || prune.PreviousHash == "" {
		t.Fatalf("prune event = %+v", prune)
	}
	// The anchor keeps the pruned chain verifiable, and the sweep is idempotent.
	if err := st.VerifyAuditChain(); err != nil {
		t.Fatalf("chain after prune: %v", err)
	}
	if again, err := st.SweepAuditRetention(now); err != nil || again.Deleted != 0 {
		t.Fatalf("second sweep = %+v err=%v", again, err)
	}
	// Altering a retained event is still detected after pruning.
	if err := st.DB().Exec("UPDATE audit_events SET details = ? WHERE id = ?", `{"changed":true}`, recent.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.VerifyAuditChain(); !errors.Is(err, ErrAuditIntegrity) {
		t.Fatalf("tampered chain after prune = %v, want integrity error", err)
	}
}

func TestAuditRetentionSweepCanPruneEveryEventAndStillVerify(t *testing.T) {
	st := newTestStore(t)
	now := time.Now().UTC()
	for _, action := range []string{"old.one", "old.two"} {
		if err := st.AppendAuditEvent(&AuditEvent{TenantID: 1, ActorTenantID: 1, Action: action, ResultCode: "OK", CreatedAt: now.AddDate(0, 0, -60)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetAuditRetention(30); err != nil {
		t.Fatal(err)
	}
	sweep, err := st.SweepAuditRetention(now)
	if err != nil || sweep.Deleted != 2 {
		t.Fatalf("sweep = %+v err=%v", sweep, err)
	}
	var rows []AuditEvent
	if err := st.DB().Order("id asc").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Action != "audit.retention.prune" {
		t.Fatalf("rows after full prune = %+v", rows)
	}
	if err := st.VerifyAuditChain(); err != nil {
		t.Fatalf("chain after full prune: %v", err)
	}
	// A later event continues from the prune event.
	if err := st.AppendAuditEvent(&AuditEvent{TenantID: 1, ActorTenantID: 1, Action: "after.prune", ResultCode: "OK"}); err != nil {
		t.Fatal(err)
	}
	if err := st.VerifyAuditChain(); err != nil {
		t.Fatalf("chain after prune append: %v", err)
	}
}

func TestTenantAuditExportAndIntegrityStayScopedAndDetectTampering(t *testing.T) {
	st := newTestStore(t)
	first := &AuditEvent{TenantID: 1, ActorTenantID: 1, Action: "tenant.one.a", ResultCode: "OK"}
	second := &AuditEvent{TenantID: 1, ActorTenantID: 1, Action: "tenant.one.b", ResultCode: "OK"}
	other := &AuditEvent{TenantID: 2, ActorTenantID: 2, Action: "tenant.two", ResultCode: "OK"}
	target := uint(1)
	cross := &AuditEvent{TenantID: 1, ActorTenantID: 2, TargetTenantID: &target, Reason: "incident review", Action: "platform.capability.issue", ResultCode: "OK"}
	for _, ev := range []*AuditEvent{first, other, second, cross} {
		if err := st.AppendAuditEvent(ev); err != nil {
			t.Fatal(err)
		}
	}
	report, err := st.VerifyTenantAuditIntegrity(1)
	if err != nil || !report.Verified || report.EventsChecked != 2 || report.FirstMismatchID != 0 {
		t.Fatalf("tenant 1 integrity = %+v err=%v", report, err)
	}
	if _, err := st.VerifyTenantAuditIntegrity(0); !errors.Is(err, ErrTenantContextRequired) {
		t.Fatalf("missing tenant integrity error = %v", err)
	}

	page1, err := st.ExportAuditEventsForTenant(1, 0, 1)
	if err != nil || len(page1.Events) != 1 || page1.Events[0].ID != first.ID || page1.NextAfterID != first.ID {
		t.Fatalf("page 1 = %+v err=%v", page1, err)
	}
	if page1.Digest == "" || !page1.Integrity.Verified || page1.Integrity.EventsChecked != 1 {
		t.Fatalf("page 1 integrity = %+v digest=%q", page1.Integrity, page1.Digest)
	}
	page2, err := st.ExportAuditEventsForTenant(1, page1.NextAfterID, 10)
	if err != nil || len(page2.Events) != 1 || page2.Events[0].ID != second.ID || page2.NextAfterID != 0 {
		t.Fatalf("page 2 = %+v err=%v", page2, err)
	}
	all, err := st.ExportAuditEventsForTenant(1, 0, 500)
	if err != nil || len(all.Events) != 2 {
		t.Fatalf("full export = %+v err=%v", all, err)
	}
	for _, row := range all.Events {
		if row.TenantID != 1 || row.TargetTenantID != nil || row.ID == other.ID || row.Action == cross.Action {
			t.Fatalf("export leaked a foreign or platform event: %+v", row)
		}
	}

	// Altering one tenant's event is detected by that tenant alone.
	if err := st.DB().Exec("UPDATE audit_events SET details = ? WHERE id = ?", `{"changed":true}`, second.ID).Error; err != nil {
		t.Fatal(err)
	}
	report, err = st.VerifyTenantAuditIntegrity(1)
	if err != nil || report.Verified || report.FirstMismatchID != second.ID || report.EventsChecked != 2 {
		t.Fatalf("tampered tenant 1 integrity = %+v err=%v", report, err)
	}
	if otherReport, err := st.VerifyTenantAuditIntegrity(2); err != nil || !otherReport.Verified || otherReport.EventsChecked != 1 {
		t.Fatalf("tenant 2 integrity = %+v err=%v", otherReport, err)
	}
	tampered, err := st.ExportAuditEventsForTenant(1, 0, 500)
	if err != nil || tampered.Integrity.Verified || tampered.Integrity.FirstMismatchID != second.ID {
		t.Fatalf("tampered export = %+v err=%v", tampered.Integrity, err)
	}
}

func TestConcurrentAuditAppendsKeepOneChain(t *testing.T) {
	st := newTestStore(t)
	const workers, perWorker = 8, 5
	var wg sync.WaitGroup
	errs := make(chan error, workers*perWorker)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				if err := st.AppendAuditEvent(&AuditEvent{TenantID: uint(1 + w%2), ActorTenantID: uint(1 + w%2), Action: "concurrent", ResultCode: "OK"}); err != nil {
					errs <- err
					return
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent append: %v", err)
	}
	if err := st.VerifyAuditChain(); err != nil {
		t.Fatalf("chain after concurrent appends: %v", err)
	}
	var count int64
	if err := st.DB().Model(&AuditEvent{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != workers*perWorker {
		t.Fatalf("audit rows = %d, want %d", count, workers*perWorker)
	}
}
