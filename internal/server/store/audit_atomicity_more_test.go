package store

import (
	"errors"
	"testing"

	"aiseed.ai/aiseed/internal/server/bus"
	"gorm.io/gorm"
)

const auditAtomicityCallback = "test:audit_atomicity_failure"

func injectAuditCreateFailure(t *testing.T, st *Store) func() {
	t.Helper()
	if err := st.DB().Callback().Create().Before("gorm:create").Register(auditAtomicityCallback, func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "AuditEvent" {
			tx.AddError(errors.New("injected audit failure"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	return func() { _ = st.DB().Callback().Create().Remove(auditAtomicityCallback) }
}

func TestCreateBenchmarkRollsBackWhenAuditAppendFails(t *testing.T) {
	st, err := Open("file:audit_benchmark_create?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tenantID := requirementTestTenant(t, st)
	cleanup := injectAuditCreateFailure(t, st)
	defer cleanup()
	if run, err := st.CreateBenchmarkRun(&BenchmarkRun{TenantID: tenantID, Name: "audit-create", NumGPUs: 1}, BenchmarkConflictStart); err == nil || run != nil {
		t.Fatalf("create = run=%+v err=%v", run, err)
	}
	var runs, reservations int64
	if err := st.DB().Model(&BenchmarkRun{}).Where("name = ?", "audit-create").Count(&runs).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Model(&TenantQuotaReservation{}).Where("resource_type = ?", "benchmark").Count(&reservations).Error; err != nil {
		t.Fatal(err)
	}
	if runs != 0 || reservations != 0 {
		t.Fatalf("audit failure left benchmark state: runs=%d reservations=%d", runs, reservations)
	}
}

func TestCancelBenchmarkRollsBackWhenAuditAppendFails(t *testing.T) {
	st, err := Open("file:audit_benchmark_cancel?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tenantID := requirementTestTenant(t, st)
	run, err := st.CreateBenchmarkRun(&BenchmarkRun{TenantID: tenantID, Name: "audit-cancel", NumGPUs: 1}, BenchmarkConflictStart)
	if err != nil {
		t.Fatal(err)
	}
	cleanup := injectAuditCreateFailure(t, st)
	defer cleanup()
	if err := st.CancelBenchmarkRun(run.ID, "cancel"); err == nil {
		t.Fatal("cancel unexpectedly succeeded")
	}
	got, err := st.GetBenchmarkRun(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State == "canceled" {
		t.Fatalf("benchmark state committed despite audit failure: %+v", got)
	}
	var active int64
	if err := st.DB().Model(&TenantQuotaReservation{}).Where("resource_type = ? AND resource_id = ? AND state <> ?", "benchmark", run.ID, QuotaReservationReleased).Count(&active).Error; err != nil {
		t.Fatal(err)
	}
	if active == 0 {
		t.Fatal("benchmark reservation released despite audit failure")
	}
}

func TestDeleteBenchmarkRollsBackWhenAuditAppendFails(t *testing.T) {
	st, err := Open("file:audit_benchmark_delete?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	run, err := st.CreateBenchmarkRun(&BenchmarkRun{Name: "audit-delete", State: "done"}, BenchmarkConflictStart)
	if err != nil {
		t.Fatal(err)
	}
	cleanup := injectAuditCreateFailure(t, st)
	defer cleanup()
	if err := st.DeleteBenchmarkRun(run.ID); err == nil {
		t.Fatal("delete unexpectedly succeeded")
	}
	if _, err := st.GetBenchmarkRun(run.ID); err != nil {
		t.Fatalf("benchmark deleted despite audit failure: %v", err)
	}
}

func TestDeleteDeploymentRollsBackWhenAuditAppendFails(t *testing.T) {
	st := newTestStore(t)
	tenantID := requirementTestTenant(t, st)
	dep, err := st.CreateDeploymentWithRequirements(&Deployment{TenantID: tenantID, Name: "audit-deployment", ServedName: "audit-deployment"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	cleanup := injectAuditCreateFailure(t, st)
	defer cleanup()
	if err := st.DeleteDeployment(dep.ID); err == nil {
		t.Fatal("delete unexpectedly succeeded")
	}
	if _, err := st.GetDeployment(dep.ID); err != nil {
		t.Fatalf("deployment deleted despite audit failure: %v", err)
	}
}

func TestSetTenantQuotaRollsBackWhenAuditAppendFails(t *testing.T) {
	st := newTestStore(t)
	tenantID := requirementTestTenant(t, st)
	cleanup := injectAuditCreateFailure(t, st)
	defer cleanup()
	if err := st.SetTenantQuota(tenantID, QuotaInstances, 3, 7); err == nil {
		t.Fatal("quota update unexpectedly succeeded")
	}
	var count int64
	if err := st.DB().Model(&TenantQuotaPolicy{}).Where("tenant_id = ? AND dimension = ?", tenantID, QuotaInstances).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("default quota policy disappeared after audit failure: %d", count)
	}
	var policy TenantQuotaPolicy
	if err := st.DB().Where("tenant_id = ? AND dimension = ?", tenantID, QuotaInstances).First(&policy).Error; err != nil {
		t.Fatal(err)
	}
	if policy.Limit != 0 {
		t.Fatalf("quota policy changed despite audit failure: %+v", policy)
	}
}
