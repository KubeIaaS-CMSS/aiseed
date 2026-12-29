package store

import (
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/bus"
)

func TestTenantQuotaReservationsRejectMissingTenantContext(t *testing.T) {
	st := newTestStore(t)
	for _, reserve := range []func() error{
		func() error {
			return st.ReserveTenantResources(0, "deployment", 1, map[string]int64{QuotaDeployments: 1})
		},
		func() error {
			return st.ReserveTenantResourcesPending(0, "deployment", 1, map[string]int64{QuotaDeployments: 1})
		},
	} {
		if err := reserve(); !errors.Is(err, ErrTenantContextRequired) {
			t.Fatalf("missing tenant reservation error = %v", err)
		}
	}
}

func TestTenantQuotaReservationIsHardAndIdempotent(t *testing.T) {
	st := newTestStore(t)
	var tenant Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.SetTenantQuota(tenant.ID, QuotaDeployments, 1, 1); err != nil {
		t.Fatal(err)
	}
	first, err := st.CreateDeploymentWithRequirements(&Deployment{TenantID: tenant.ID, Name: "quota-one", ServedName: "quota-one", Replicas: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateDeploymentWithRequirements(&Deployment{TenantID: tenant.ID, Name: "quota-two", ServedName: "quota-two", Replicas: 1}, nil); err == nil {
		t.Fatal("second deployment crossed the hard quota")
	} else {
		var exceeded *QuotaExceededError
		if !errors.As(err, &exceeded) || exceeded.Dimension != QuotaDeployments {
			t.Fatalf("quota error = %v", err)
		}
	}
	policy, usage, err := st.TenantQuota(tenant.ID, QuotaDeployments)
	if err != nil || policy.Limit != 1 || usage.Running != 1 {
		t.Fatalf("policy=%+v usage=%+v err=%v", policy, usage, err)
	}
	if err := st.ReserveTenantResources(tenant.ID, "deployment", first.ID, map[string]int64{QuotaDeployments: 1}); err != nil {
		t.Fatal(err)
	}
	_, usage, err = st.TenantQuota(tenant.ID, QuotaDeployments)
	if err != nil || usage.Running != 1 {
		t.Fatalf("idempotent reserve usage=%+v err=%v", usage, err)
	}
	if err := st.DeleteDeployment(first.ID); err != nil {
		t.Fatal(err)
	}
	_, usage, err = st.TenantQuota(tenant.ID, QuotaDeployments)
	if err != nil || usage.Running != 0 || usage.Reserved != 0 {
		t.Fatalf("released usage=%+v err=%v", usage, err)
	}
	if _, err := st.CreateDeploymentWithRequirements(&Deployment{TenantID: tenant.ID, Name: "quota-three", ServedName: "quota-three", Replicas: 1}, nil); err != nil {
		t.Fatalf("quota was not released: %v", err)
	}
}

func TestTenantQuotaTracksDeploymentFootprint(t *testing.T) {
	st := newTestStore(t)
	var tenant Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeploymentWithRequirements(&Deployment{
		TenantID: tenant.ID, Name: "footprint", ServedName: "footprint", Replicas: 2,
		VRAMLimitBytes: 4 << 30, CPULimitMillis: 1500, MemoryLimitBytes: 8 << 30,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for dimension, want := range map[string]int64{
		QuotaDeployments:    1,
		QuotaInstances:      2,
		QuotaGPUCards:       2,
		QuotaGPUMemoryBytes: 8 << 30,
		QuotaCPUMilliCores:  3000,
		QuotaMemoryBytes:    16 << 30,
	} {
		_, usage, err := st.TenantQuota(tenant.ID, dimension)
		if err != nil || usage.Running != want {
			t.Fatalf("dimension=%s usage=%+v want=%d err=%v", dimension, usage, want, err)
		}
	}
	if err := st.ReleaseTenantReservations(tenant.ID, "deployment", dep.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.ReleaseTenantReservations(tenant.ID, "deployment", dep.ID); err != nil {
		t.Fatal(err)
	}
}

func TestTenantQuotaReservationAdjustsAndReleasesRemovedDimensions(t *testing.T) {
	st := newTestStore(t)
	var tenant Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.SetTenantQuota(tenant.ID, QuotaGPUCards, 3, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.SetTenantQuota(tenant.ID, QuotaMemoryBytes, 16, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.ReserveTenantResources(tenant.ID, "deployment", 99, map[string]int64{QuotaGPUCards: 2, QuotaMemoryBytes: 8}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReserveTenantResources(tenant.ID, "deployment", 99, map[string]int64{QuotaGPUCards: 1}); err != nil {
		t.Fatal(err)
	}
	_, cards, err := st.TenantQuota(tenant.ID, QuotaGPUCards)
	if err != nil || cards.Running != 1 {
		t.Fatalf("adjusted cards usage=%+v err=%v", cards, err)
	}
	_, memory, err := st.TenantQuota(tenant.ID, QuotaMemoryBytes)
	if err != nil || memory.Running != 0 {
		t.Fatalf("removed dimension usage=%+v err=%v", memory, err)
	}
	if err := st.ReserveTenantResources(tenant.ID, "deployment", 99, map[string]int64{QuotaGPUCards: 3}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReserveTenantResources(tenant.ID, "deployment", 99, map[string]int64{QuotaGPUCards: 4}); err == nil {
		t.Fatal("increasing an existing reservation crossed the hard limit")
	}
}

func TestTenantQuotaPendingReservationPromotesAndReleasesExactlyOnce(t *testing.T) {
	st := newTestStore(t)
	var tenant Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.SetTenantQuota(tenant.ID, QuotaGPUCards, 2, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.ReserveTenantResourcesPending(tenant.ID, "cloud_lease", 77, map[string]int64{QuotaGPUCards: 2}); err != nil {
		t.Fatal(err)
	}
	_, usage, err := st.TenantQuota(tenant.ID, QuotaGPUCards)
	if err != nil || usage.Reserved != 2 || usage.Running != 0 {
		t.Fatalf("pending usage=%+v err=%v", usage, err)
	}
	if err := st.PromoteTenantReservations(tenant.ID, "cloud_lease", 77); err != nil {
		t.Fatal(err)
	}
	if err := st.PromoteTenantReservations(tenant.ID, "cloud_lease", 77); err != nil {
		t.Fatal(err)
	}
	_, usage, err = st.TenantQuota(tenant.ID, QuotaGPUCards)
	if err != nil || usage.Reserved != 0 || usage.Running != 2 {
		t.Fatalf("promoted usage=%+v err=%v", usage, err)
	}
	if err := st.ReleaseTenantReservations(tenant.ID, "cloud_lease", 77); err != nil {
		t.Fatal(err)
	}
	if err := st.ReleaseTenantReservations(tenant.ID, "cloud_lease", 77); err != nil {
		t.Fatal(err)
	}
	_, usage, err = st.TenantQuota(tenant.ID, QuotaGPUCards)
	if err != nil || usage.Reserved != 0 || usage.Running != 0 {
		t.Fatalf("released usage=%+v err=%v", usage, err)
	}
}

func TestTenantQuotaReservationPersistsAcrossStoreRestartAndIsolatesTenants(t *testing.T) {
	path := t.TempDir() + "/quota-restart.db"
	st, err := Open(path, bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defaultTenant := testTenantID(t, st)
	other, err := st.CreateTenant("tenant-b", "Tenant B", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint{defaultTenant, other.ID} {
		if err := st.SetTenantQuota(id, QuotaGPUCards, 2, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.ReserveTenantResourcesPending(defaultTenant, "restart-lease", 41, map[string]int64{QuotaGPUCards: 2}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	st, err = Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_, usage, err := st.TenantQuota(defaultTenant, QuotaGPUCards)
	if err != nil || usage.Reserved != 2 || usage.Running != 0 {
		t.Fatalf("pending reservation lost across restart: usage=%+v err=%v", usage, err)
	}
	_, otherUsage, err := st.TenantQuota(other.ID, QuotaGPUCards)
	if err != nil || otherUsage.Reserved != 0 || otherUsage.Running != 0 {
		t.Fatalf("tenant isolation broken before promotion: usage=%+v err=%v", otherUsage, err)
	}
	if err := st.PromoteTenantReservations(defaultTenant, "restart-lease", 41); err != nil {
		t.Fatal(err)
	}
	if err := st.PromoteTenantReservations(defaultTenant, "restart-lease", 41); err != nil {
		t.Fatal(err)
	}
	if err := st.ReleaseTenantReservations(defaultTenant, "restart-lease", 41); err != nil {
		t.Fatal(err)
	}
	if err := st.ReleaseTenantReservations(defaultTenant, "restart-lease", 41); err != nil {
		t.Fatal(err)
	}
	if err := st.ReserveTenantResourcesPending(other.ID, "new-lease", 51, map[string]int64{QuotaGPUCards: 1}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReleaseTenantReservations(defaultTenant, "restart-lease", 41); err != nil {
		t.Fatal(err)
	}
	_, usage, err = st.TenantQuota(defaultTenant, QuotaGPUCards)
	if err != nil || usage.Reserved != 0 || usage.Running != 0 {
		t.Fatalf("tenant A not released: usage=%+v err=%v", usage, err)
	}
	_, otherUsage, err = st.TenantQuota(other.ID, QuotaGPUCards)
	if err != nil || otherUsage.Reserved != 1 || otherUsage.Running != 0 {
		t.Fatalf("duplicate release affected tenant B: usage=%+v err=%v", otherUsage, err)
	}
}

func TestBenchmarkQuotaFollowsExecutionLifecycle(t *testing.T) {
	st := newTestStore(t)
	tenantID := testTenantID(t, st)
	if err := st.SetTenantQuota(tenantID, QuotaBenchmarkGPUs, 2, 1); err != nil {
		t.Fatal(err)
	}
	run, err := st.CreateBenchmarkRun(&BenchmarkRun{TenantID: tenantID, Name: "quota-benchmark", LoadOrigin: "server", NumGPUs: 2}, BenchmarkConflictStart)
	if err != nil {
		t.Fatal(err)
	}
	_, usage, err := st.TenantQuota(tenantID, QuotaBenchmarkGPUs)
	if err != nil || usage.Reserved != 2 || usage.Running != 0 {
		t.Fatalf("created benchmark usage=%+v err=%v", usage, err)
	}
	if err := st.ApplyBenchmarkStatus(0, proto.BenchmarkStatus{ID: run.ID, State: "running"}); err != nil {
		t.Fatal(err)
	}
	_, usage, err = st.TenantQuota(tenantID, QuotaBenchmarkGPUs)
	if err != nil || usage.Reserved != 0 || usage.Running != 2 {
		t.Fatalf("running benchmark usage=%+v err=%v", usage, err)
	}
	if err := st.ApplyBenchmarkStatus(0, proto.BenchmarkStatus{ID: run.ID, State: "done"}); err != nil {
		t.Fatal(err)
	}
	_, usage, err = st.TenantQuota(tenantID, QuotaBenchmarkGPUs)
	if err != nil || usage.Reserved != 0 || usage.Running != 0 {
		t.Fatalf("terminal benchmark usage=%+v err=%v", usage, err)
	}
}

func TestQueuedBenchmarkAdmissionReleasesRemovedGPUReservation(t *testing.T) {
	st := newTestStore(t)
	tenantID := testTenantID(t, st)
	if err := st.SetTenantQuota(tenantID, QuotaBenchmarkGPUs, 2, 1); err != nil {
		t.Fatal(err)
	}
	run, err := st.CreateBenchmarkRun(&BenchmarkRun{TenantID: tenantID, Name: "queued-benchmark", LoadOrigin: "server", State: "queued", NumGPUs: 2}, BenchmarkConflictQueue)
	if err != nil {
		t.Fatal(err)
	}
	_, usage, err := st.TenantQuota(tenantID, QuotaBenchmarkGPUs)
	if err != nil || usage.Reserved != 2 {
		t.Fatalf("queued usage=%+v err=%v", usage, err)
	}
	out, err := st.AdmitBenchmarkRuns(BenchmarkAdmissionRound{
		Now:     time.Now().UTC(),
		MaxWait: time.Hour,
		Admit:   []BenchmarkAdmission{{RunID: run.ID, NumGPUs: intPtr(0)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Admitted) != 1 {
		t.Fatalf("admitted=%+v", out.Admitted)
	}
	_, usage, err = st.TenantQuota(tenantID, QuotaBenchmarkGPUs)
	if err != nil || usage.Reserved != 0 || usage.Running != 0 {
		t.Fatalf("admission usage=%+v err=%v", usage, err)
	}
}

func TestBatchQuotaReservationFollowsAsyncLifecycle(t *testing.T) {
	st := newTestStore(t)
	tenantID := testTenantID(t, st)
	if err := st.SetTenantQuota(tenantID, QuotaBatchBenchmarkConcurrency, 1, 1); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	b := &Batch{ID: "quota-batch", TenantID: tenantID, UserID: 1, Endpoint: "/v1/chat/completions", InputFileID: "input", CompletionWindow: "24h", Status: BatchValidating, ExpiresAt: now.Add(time.Hour), CreatedAt: now}
	seedBatchInput(t, st, b)
	if err := st.CreateBatch(b, nil); err != nil {
		t.Fatal(err)
	}
	_, usage, err := st.TenantQuota(tenantID, QuotaBatchBenchmarkConcurrency)
	if err != nil || usage.Reserved != 1 || usage.Running != 0 {
		t.Fatalf("created batch usage=%+v err=%v", usage, err)
	}
	if ok, err := st.StartBatchForTenant(b.ID, tenantID, now.Add(time.Second)); err != nil || !ok {
		t.Fatalf("start ok=%t err=%v", ok, err)
	}
	_, usage, err = st.TenantQuota(tenantID, QuotaBatchBenchmarkConcurrency)
	if err != nil || usage.Reserved != 0 || usage.Running != 1 {
		t.Fatalf("running batch usage=%+v err=%v", usage, err)
	}
	if err := st.FinishBatchForTenant(b.ID, tenantID, BatchFinish{Status: BatchCompleted, At: now.Add(2 * time.Second)}); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishBatchForTenant(b.ID, tenantID, BatchFinish{Status: BatchCompleted, At: now.Add(3 * time.Second)}); !errors.Is(err, ErrBatchTerminal) {
		t.Fatalf("second finish err=%v, want ErrBatchTerminal", err)
	}
	_, usage, err = st.TenantQuota(tenantID, QuotaBatchBenchmarkConcurrency)
	if err != nil || usage.Reserved != 0 || usage.Running != 0 {
		t.Fatalf("finished batch usage=%+v err=%v", usage, err)
	}
}

func TestBatchQuotaRejectsConcurrentCreation(t *testing.T) {
	st := newTestStore(t)
	tenantID := testTenantID(t, st)
	if err := st.SetTenantQuota(tenantID, QuotaBatchBenchmarkConcurrency, 1, 1); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	first := &Batch{ID: "quota-batch-first", TenantID: tenantID, UserID: 1, Endpoint: "/v1/chat/completions", InputFileID: "input-1", CompletionWindow: "24h", Status: BatchValidating, ExpiresAt: now.Add(time.Hour), CreatedAt: now}
	seedBatchInput(t, st, first)
	if err := st.CreateBatch(first, nil); err != nil {
		t.Fatal(err)
	}
	second := &Batch{ID: "quota-batch-second", TenantID: tenantID, UserID: 1, Endpoint: "/v1/chat/completions", InputFileID: "input-2", CompletionWindow: "24h", Status: BatchValidating, ExpiresAt: now.Add(time.Hour), CreatedAt: now}
	seedBatchInput(t, st, second)
	if err := st.CreateBatch(second, nil); err == nil {
		t.Fatal("second batch crossed the hard concurrency quota")
	} else {
		var exceeded *QuotaExceededError
		if !errors.As(err, &exceeded) || exceeded.Dimension != QuotaBatchBenchmarkConcurrency {
			t.Fatalf("quota error=%v", err)
		}
	}
}

func TestBatchQuotaReservationsRecoverBeforeResume(t *testing.T) {
	st := newTestStore(t)
	tenantID := testTenantID(t, st)
	if err := st.SetTenantQuota(tenantID, QuotaBatchBenchmarkConcurrency, 1, 1); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	batch := &Batch{ID: "quota-batch-restart", TenantID: tenantID, UserID: 1, Endpoint: "/v1/chat/completions", InputFileID: "input", CompletionWindow: "24h", Status: BatchInProgress, ExpiresAt: now.Add(time.Hour), CreatedAt: now}
	seedBatchInput(t, st, batch)
	if err := st.CreateBatch(batch, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Where("resource_type = ?", "batch").Delete(&TenantQuotaReservation{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Model(&TenantQuotaUsage{}).Where("tenant_id = ? AND dimension = ?", tenantID, QuotaBatchBenchmarkConcurrency).Updates(map[string]any{"reserved": 0, "running": 0}).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureBatchQuotaReservations(); err != nil {
		t.Fatal(err)
	}
	_, usage, err := st.TenantQuota(tenantID, QuotaBatchBenchmarkConcurrency)
	if err != nil || usage.Reserved != 0 || usage.Running != 1 {
		t.Fatalf("recovered batch usage=%+v err=%v", usage, err)
	}
}

func TestTenantQuotaReservationReleaseKeepsUsageUntilCompletion(t *testing.T) {
	st := newTestStore(t)
	tenantID := testTenantID(t, st)
	if err := st.SetTenantQuota(tenantID, QuotaGPUCards, 1, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.ReserveTenantResources(tenantID, "deployment", 91, map[string]int64{QuotaGPUCards: 1}); err != nil {
		t.Fatal(err)
	}
	if err := st.BeginTenantReservationRelease(tenantID, "deployment", 91); err != nil {
		t.Fatal(err)
	}
	var row TenantQuotaReservation
	if err := st.DB().Where("tenant_id = ? AND resource_type = ? AND resource_id = ?", tenantID, "deployment", 91).First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.State != QuotaReservationReleasing {
		t.Fatalf("reservation state=%q", row.State)
	}
	_, usage, err := st.TenantQuota(tenantID, QuotaGPUCards)
	if err != nil || usage.Reserved != 1 || usage.Running != 0 {
		t.Fatalf("releasing usage=%+v err=%v", usage, err)
	}
	if err := st.ReserveTenantResources(tenantID, "deployment", 92, map[string]int64{QuotaGPUCards: 1}); err == nil {
		t.Fatal("releasing reservation stopped counting against the hard quota")
	} else {
		var exceeded *QuotaExceededError
		if !errors.Is(err, ErrTenantQuotaReleasing) && !errors.As(err, &exceeded) {
			// The existing owner is still counted; either explicit state refusal or
			// the hard quota rejection is acceptable for a competing owner.
			t.Fatalf("competing reservation error=%v", err)
		}
	}
	if err := st.CompleteTenantReservationRelease(tenantID, "deployment", 91); err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteTenantReservationRelease(tenantID, "deployment", 91); err != nil {
		t.Fatal(err)
	}
	_, usage, err = st.TenantQuota(tenantID, QuotaGPUCards)
	if err != nil || usage.Reserved != 0 || usage.Running != 0 {
		t.Fatalf("completed usage=%+v err=%v", usage, err)
	}
}

func TestSweepExpiredTenantQuotaReservationsIsIdempotent(t *testing.T) {
	st := newTestStore(t)
	tenantID := testTenantID(t, st)
	if err := st.SetTenantQuota(tenantID, QuotaGPUCards, 2, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.ReserveTenantResourcesPending(tenantID, TenantRequestQuotaResourceType, 93, map[string]int64{QuotaGPUCards: 2}); err != nil {
		t.Fatal(err)
	}
	past := time.Now().UTC().Add(-time.Minute)
	if err := st.DB().Model(&TenantQuotaReservation{}).Where("tenant_id = ? AND resource_type = ? AND resource_id = ?", tenantID, TenantRequestQuotaResourceType, 93).Update("expires_at", past).Error; err != nil {
		t.Fatal(err)
	}
	if count, err := st.SweepExpiredTenantReservations(time.Now().UTC()); err != nil || count != 1 {
		t.Fatalf("sweep count=%d err=%v", count, err)
	}
	if count, err := st.SweepExpiredTenantReservations(time.Now().UTC()); err != nil || count != 0 {
		t.Fatalf("second sweep count=%d err=%v", count, err)
	}
	_, usage, err := st.TenantQuota(tenantID, QuotaGPUCards)
	if err != nil || usage.Reserved != 0 || usage.Running != 0 {
		t.Fatalf("swept usage=%+v err=%v", usage, err)
	}
}

func TestSweepExpiredTenantQuotaReservationsDoesNotReleasePromotedOwner(t *testing.T) {
	st := newTestStore(t)
	tenantID := testTenantID(t, st)
	if err := st.ReserveTenantResourcesPending(tenantID, TenantRequestQuotaResourceType, 94, map[string]int64{QuotaGPUCards: 1}); err != nil {
		t.Fatal(err)
	}
	past := time.Now().UTC().Add(-time.Minute)
	if err := st.DB().Model(&TenantQuotaReservation{}).Where("tenant_id = ? AND resource_type = ? AND resource_id = ?", tenantID, TenantRequestQuotaResourceType, 94).Update("expires_at", past).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.PromoteTenantReservations(tenantID, TenantRequestQuotaResourceType, 94); err != nil {
		t.Fatal(err)
	}
	if count, err := st.SweepExpiredTenantReservations(time.Now().UTC()); err != nil || count != 0 {
		t.Fatalf("sweep count=%d err=%v", count, err)
	}
	_, usage, err := st.TenantQuota(tenantID, QuotaGPUCards)
	if err != nil || usage.Reserved != 0 || usage.Running != 1 {
		t.Fatalf("promoted usage=%+v err=%v", usage, err)
	}
}

func TestDurableReservationSurvivesLegacyExpiry(t *testing.T) {
	st := newTestStore(t)
	tenantID := testTenantID(t, st)
	if err := st.DB().Transaction(func(tx *gorm.DB) error {
		return reserveTenantResourcesTxState(tx, tenantID, "benchmark", 95, map[string]int64{QuotaBatchBenchmarkConcurrency: 1}, time.Now().UTC(), QuotaReservationReserved)
	}); err != nil {
		t.Fatal(err)
	}
	var row TenantQuotaReservation
	if err := st.DB().Where("tenant_id = ? AND resource_type = ? AND resource_id = ?", tenantID, "benchmark", 95).First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.ExpiresAt != nil {
		t.Fatalf("durable reservation has a lease: %+v", row)
	}
	past := time.Now().UTC().Add(-time.Minute)
	if err := st.DB().Model(&row).Update("expires_at", past).Error; err != nil {
		t.Fatal(err)
	}
	if count, err := st.SweepExpiredTenantReservations(time.Now().UTC()); err != nil || count != 0 {
		t.Fatalf("internal reserved sweep count=%d err=%v", count, err)
	}
	_, usage, err := st.TenantQuota(tenantID, QuotaBatchBenchmarkConcurrency)
	if err != nil || usage.Reserved != 1 || usage.Running != 0 {
		t.Fatalf("durable quota usage = %+v, err = %v", usage, err)
	}
}

func TestCreateTenantInitializesAllQuotaPolicies(t *testing.T) {
	st := newTestStore(t)
	tenant, err := st.CreateTenant("quota-defaults", "Quota defaults", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := st.ListTenantQuotas(tenant.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != len(tenantQuotaDimensions()) {
		t.Fatalf("quota rows=%d want=%d", len(rows), len(tenantQuotaDimensions()))
	}
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.Dimension] = true
		if row.Limit != 0 || row.Reserved != 0 || row.Running != 0 {
			t.Fatalf("default quota row=%+v", row)
		}
	}
	for _, dimension := range tenantQuotaDimensions() {
		if !seen[dimension] {
			t.Fatalf("missing default quota dimension %s", dimension)
		}
	}
}

func intPtr(v int) *int { return &v }
