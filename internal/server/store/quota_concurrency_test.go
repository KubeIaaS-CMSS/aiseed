package store

import (
	"errors"
	"testing"
	"time"
)

func TestQuotaConcurrentFirstReservationPerTenant(t *testing.T) {
	st := newTestStore(t)
	other := Tenant{Slug: "quota-other", Name: "Quota Other", Status: TenantStatusActive}
	if err := st.DB().Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	tenants := []uint{testTenantID(t, st), other.ID}
	type result struct {
		tenant uint
		err    error
	}
	start := make(chan struct{})
	results := make(chan result, 16)
	for _, tenant := range tenants {
		if err := st.SetTenantQuota(tenant, QuotaGPUCards, 1, 1); err != nil {
			t.Fatal(err)
		}
		for i := range 8 {
			go func() {
				<-start
				results <- result{tenant, st.ReserveTenantResourcesPending(tenant, "job", uint(i+1), map[string]int64{QuotaGPUCards: 1})}
			}()
		}
	}
	close(start)
	accepted := map[uint]int{}
	for range 16 {
		r := <-results
		var exceeded *QuotaExceededError
		if r.err == nil {
			accepted[r.tenant]++
		} else if !errors.As(r.err, &exceeded) || exceeded.TenantID != r.tenant || exceeded.Used != 1 {
			t.Errorf("reservation: %v", r.err)
		}
	}
	for _, tenant := range tenants {
		_, usage, err := st.TenantQuota(tenant, QuotaGPUCards)
		if err != nil || accepted[tenant] != 1 || usage.Reserved != 1 || usage.Running != 0 {
			t.Fatalf("tenant %d accepted=%d usage=%+v err=%v", tenant, accepted[tenant], usage, err)
		}
	}
}

func TestQuotaRecoveryMovesEqualAmountWithoutDoubleCounting(t *testing.T) {
	st := newTestStore(t)
	tenant := testTenantID(t, st)
	now := time.Now().UTC()
	b := &Batch{ID: "resume-state", TenantID: tenant, UserID: 1, Endpoint: "/v1/chat/completions", InputFileID: "input", CompletionWindow: "24h", Status: BatchValidating, ExpiresAt: now.Add(time.Hour), CreatedAt: now}
	seedBatchInput(t, st, b)
	if err := st.CreateBatch(b, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Model(b).Update("status", BatchInProgress).Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := st.EnsureBatchQuotaReservations(); err != nil {
			t.Fatal(err)
		}
		_, usage, err := st.TenantQuota(tenant, QuotaBatchBenchmarkConcurrency)
		if err != nil || usage.Running != 1 || usage.Reserved != 0 {
			t.Fatalf("usage=%+v err=%v", usage, err)
		}
	}
}

func TestQuotaMultiNodeScaleRetainsContainerLimits(t *testing.T) {
	st := newTestStore(t)
	tenant := testTenantID(t, st)
	dep, err := st.CreateDeployment(&Deployment{TenantID: tenant, Name: "limits", Replicas: 1, NNodes: 2, NodeIDs: "[1,2]", CPULimitMillis: 1000, MemoryLimitBytes: 1024, VRAMLimitBytes: 512})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetTenantQuota(tenant, QuotaCPUMilliCores, 1500, 1); err != nil {
		t.Fatal(err)
	}
	patch := ReplicaUnitsPatch{NodeIDs: "[1,2,3,4]", NodeID: 1, Replicas: 2}
	var exceeded *QuotaExceededError
	if err := st.SetDeploymentReplicaUnits(dep.ID, patch); !errors.As(err, &exceeded) || exceeded.Dimension != QuotaCPUMilliCores {
		t.Fatalf("CPU admission: %v", err)
	}
	if err := st.SetTenantQuota(tenant, QuotaCPUMilliCores, 2000, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.SetDeploymentReplicaUnits(dep.ID, patch); err != nil {
		t.Fatal(err)
	}
	for dim, want := range map[string]int64{QuotaCPUMilliCores: 2000, QuotaMemoryBytes: 2048, QuotaGPUMemoryBytes: 1024} {
		_, usage, err := st.TenantQuota(tenant, dim)
		if err != nil || usage.Running != want {
			t.Errorf("%s usage=%+v err=%v", dim, usage, err)
		}
	}
}

func TestQuotaTransitionDoesNotAffectSameIDInAnotherTenant(t *testing.T) {
	st := newTestStore(t)
	first := testTenantID(t, st)
	other := Tenant{Slug: "separate", Name: "Separate", Status: TenantStatusActive}
	if err := st.DB().Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint{first, other.ID} {
		if err := st.ReserveTenantResourcesPending(id, "job", 7, map[string]int64{QuotaGPUCards: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.PromoteTenantReservations(first, "job", 7); err != nil {
		t.Fatal(err)
	}
	check := func() {
		_, u, err := st.TenantQuota(other.ID, QuotaGPUCards)
		if err != nil || u.Running != 0 || u.Reserved != 1 {
			t.Errorf("other tenant usage=%+v err=%v", u, err)
		}
	}
	check()
	if err := st.ReleaseTenantReservations(first, "job", 7); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestQuotaZeroReleasesDimensionAndInvalidAmountsRollBack(t *testing.T) {
	st := newTestStore(t)
	id := testTenantID(t, st)
	reserve := func(job uint, amount int64) error {
		return st.ReserveTenantResources(id, "job", job, map[string]int64{QuotaGPUCards: amount})
	}
	if err := reserve(1, 1); err != nil {
		t.Fatal(err)
	}
	if err := reserve(1, -1); err == nil {
		t.Error("negative amount accepted")
	}
	if err := reserve(2, 1<<63-1); err == nil {
		t.Error("usage overflow accepted")
	}
	if err := reserve(1, 0); err != nil {
		t.Fatal(err)
	}
	_, u, err := st.TenantQuota(id, QuotaGPUCards)
	if err != nil || u.Running != 0 || u.Reserved != 0 {
		t.Errorf("usage=%+v err=%v", u, err)
	}
}

func TestQuotaInactiveTenantAllowsOnlyRelease(t *testing.T) {
	for _, status := range []string{TenantStatusSuspended, TenantStatusDeleting} {
		t.Run(status, func(t *testing.T) {
			st := newTestStore(t)
			id := testTenantID(t, st)
			if err := st.ReserveTenantResourcesPending(id, "job", 1, map[string]int64{QuotaGPUCards: 1}); err != nil {
				t.Fatal(err)
			}
			if err := st.DB().Model(&Tenant{}).Where("id = ?", id).Update("status", status).Error; err != nil {
				t.Fatal(err)
			}
			if err := st.ReserveTenantResources(id, "job", 2, map[string]int64{QuotaGPUCards: 1}); !errors.Is(err, ErrTenantSuspended) {
				t.Errorf("create=%v", err)
			}
			if err := st.PromoteTenantReservations(id, "job", 1); !errors.Is(err, ErrTenantSuspended) {
				t.Errorf("promote=%v", err)
			}
			if err := st.ReleaseTenantReservations(id, "job", 1); err != nil {
				t.Fatal(err)
			}
			_, u, err := st.TenantQuota(id, QuotaGPUCards)
			if err != nil || u.Running != 0 || u.Reserved != 0 {
				t.Errorf("usage=%+v err=%v", u, err)
			}
		})
	}
}
func TestQuotaDeploymentFootprintOverflowRollsBack(t *testing.T) {
	st := newTestStore(t)
	id := testTenantID(t, st)
	if _, err := st.CreateDeployment(&Deployment{TenantID: id, Name: "overflow", Replicas: 4, MemoryLimitBytes: 1 << 62}); err == nil {
		t.Fatal("overflow accepted")
	}
	_, u, err := st.TenantQuota(id, QuotaDeployments)
	if err != nil || u.Running != 0 || u.Reserved != 0 {
		t.Errorf("usage=%+v err=%v", u, err)
	}
}
func TestQuotaBenchmarkSharesBatchLimitWithoutGPU(t *testing.T) {
	st := newTestStore(t)
	id := testTenantID(t, st)
	if err := st.SetTenantQuota(id, QuotaBatchBenchmarkConcurrency, 1, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.ReserveTenantResourcesPending(id, "batch", 7, map[string]int64{QuotaBatchBenchmarkConcurrency: 1}); err != nil {
		t.Fatal(err)
	}
	var exceeded *QuotaExceededError
	if _, err := st.CreateBenchmarkRun(&BenchmarkRun{TenantID: id, LoadOrigin: "server", Name: "blocked"}, BenchmarkConflictStart); !errors.As(err, &exceeded) || exceeded.Dimension != QuotaBatchBenchmarkConcurrency {
		t.Fatalf("benchmark admission=%v", err)
	}
}
