package store

import (
	"sync"
	"testing"
)

// A failure while writing the reservation must roll back the deployment row and
// every quota counter in the same transaction: a deployment never exists
// without its accounted footprint, and a retry after the fault clears succeeds.
func TestQuotaReservationWriteFailureRollsBackDeploymentCreation(t *testing.T) {
	st := newTestStore(t)
	tenant := testTenantID(t, st)
	if err := st.DB().Exec(`CREATE TRIGGER reject_quota_reservation BEFORE INSERT ON tenant_quota_reservations
		WHEN NEW.resource_type = 'deployment' BEGIN SELECT RAISE(ABORT, 'quota reservation write failed'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateDeploymentWithRequirements(&Deployment{TenantID: tenant, Name: "atomic", ServedName: "atomic", Replicas: 1}, nil); err == nil {
		t.Fatal("deployment was persisted without its reservation")
	}
	var deployments, reservations int64
	if err := st.DB().Model(&Deployment{}).Where("tenant_id = ?", tenant).Count(&deployments).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Model(&TenantQuotaReservation{}).Where("tenant_id = ?", tenant).Count(&reservations).Error; err != nil {
		t.Fatal(err)
	}
	_, usage, err := st.TenantQuota(tenant, QuotaDeployments)
	if err != nil || deployments != 0 || reservations != 0 || usage.Running != 0 || usage.Reserved != 0 {
		t.Fatalf("after rejected creation deployments=%d reservations=%d usage=%+v err=%v", deployments, reservations, usage, err)
	}
	if err := st.DB().Exec(`DROP TRIGGER reject_quota_reservation`).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateDeploymentWithRequirements(&Deployment{TenantID: tenant, Name: "atomic", ServedName: "atomic", Replicas: 1}, nil); err != nil {
		t.Fatalf("retry after fault cleared: %v", err)
	}
	_, usage, err = st.TenantQuota(tenant, QuotaDeployments)
	if err != nil || usage.Running != 1 || usage.Reserved != 0 {
		t.Fatalf("after retry usage=%+v err=%v", usage, err)
	}
}

// Duplicate submissions of the same reservation under concurrency leave one
// hold: the owner and its dimension amounts identify the reservation, so
// concurrent retries neither double count nor fail with a constraint error.
func TestQuotaConcurrentDuplicateReservationCountsOnce(t *testing.T) {
	st := newTestStore(t)
	tenant := testTenantID(t, st)
	if err := st.SetTenantQuota(tenant, QuotaGPUCards, 1, 1); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	errs := make(chan error, 8)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- st.ReserveTenantResourcesPending(tenant, "job", 42, map[string]int64{QuotaGPUCards: 1})
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("duplicate reservation: %v", err)
		}
	}
	_, usage, err := st.TenantQuota(tenant, QuotaGPUCards)
	if err != nil || usage.Reserved != 1 || usage.Running != 0 {
		t.Fatalf("usage=%+v err=%v, want one reserved GPU", usage, err)
	}
	// Another owner still hits the hard limit.
	if err := st.ReserveTenantResourcesPending(tenant, "job", 43, map[string]int64{QuotaGPUCards: 1}); err == nil {
		t.Fatal("a different owner crossed the limit held by the duplicate reservation")
	}
}
