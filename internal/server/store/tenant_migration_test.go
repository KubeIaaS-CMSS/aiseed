package store

import (
	"errors"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/bus"
)

func TestTenantIdentityInitializationKeepsExplicitMembershipsIdempotently(t *testing.T) {
	st, err := Open("file:tenant-migration-test?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, _, _, err := st.EnsureAdmin("admin", "aiseed-test-password-2026"); err != nil {
		t.Fatal(err)
	}
	var tenants []Tenant
	if err := st.DB().Find(&tenants).Error; err != nil {
		t.Fatal(err)
	}
	if len(tenants) != 1 || tenants[0].Slug != defaultTenantSlug {
		t.Fatalf("tenants=%+v", tenants)
	}
	var memberships []TenantMembership
	if err := st.DB().Find(&memberships).Error; err != nil {
		t.Fatal(err)
	}
	if len(memberships) != 1 || memberships[0].Role != TenantRoleAdmin {
		t.Fatalf("memberships=%+v", memberships)
	}
	if err := st.DB().Create(&User{Username: "unassigned-account", Role: "admin"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateTenantIdentity(st.DB()); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := st.DB().Model(&TenantMembership{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("membership count=%d err=%v", count, err)
	}
}

func TestAPIKeyTenantMigrationAndResolutionStayScoped(t *testing.T) {
	st, err := Open("file:api-key-tenant-migration-test?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, _, _, err := st.EnsureAdmin("admin", "aiseed-test-password-2026"); err != nil {
		t.Fatal(err)
	}
	var admin User
	if err := st.DB().Where("username = ?", "admin").First(&admin).Error; err != nil {
		t.Fatal(err)
	}
	var tenant Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	// Initialization cannot guess ownership for an unassigned credential.
	legacy, err := st.CreateAPIKeyForTenant("unassigned-after-corruption", admin.ID, tenant.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Model(&APIKey{}).Where("prefix = ?", auth.PrefixOf(legacy)).Update("tenant_id", 0).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateAPIKeyTenantScope(st.DB()); !errors.Is(err, ErrTenantContextRequired) {
		t.Fatalf("unassigned credential accepted: %v", err)
	}
	var row APIKey
	if err := st.DB().Where("prefix = ?", auth.PrefixOf(legacy)).First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.TenantID != 0 {
		t.Fatalf("unassigned key was adopted by tenant %d", row.TenantID)
	}
	identity, ok := st.ResolveAPIKey(legacy)
	if ok {
		t.Fatalf("unassigned key authenticated: identity=%+v", identity)
	}
	// Explicit issuance cannot silently move a key to another tenant.
	second := Tenant{Slug: "second-key-tenant", Name: "Second", Status: TenantStatusActive}
	if err := st.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Create(&TenantMembership{TenantID: second.ID, UserID: admin.ID, Role: TenantRoleAdmin, Status: MembershipStatusActive, Version: 1}).Error; err != nil {
		t.Fatal(err)
	}
	full, err := st.CreateAPIKeyForTenant("scoped", admin.ID, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	identity, ok = st.ResolveAPIKey(full)
	if !ok || identity.TenantID != second.ID {
		t.Fatalf("explicit identity=%+v valid=%v", identity, ok)
	}
}

func TestDeploymentTenantScopeAllowsSameServedNamePerTenant(t *testing.T) {
	st, err := Open("file:deployment-tenant-scope-test?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, _, _, err := st.EnsureAdmin("admin", "aiseed-test-password-2026"); err != nil {
		t.Fatal(err)
	}
	var defaultTenant Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&defaultTenant).Error; err != nil {
		t.Fatal(err)
	}
	second := Tenant{Slug: "deployment-second", Name: "Second", Status: TenantStatusActive}
	if err := st.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	first, err := st.CreateDeployment(&Deployment{TenantID: defaultTenant.ID, Name: "default-deployment", ServedName: "shared-name"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateDeployment(&Deployment{TenantID: second.ID, Name: "second-deployment", ServedName: "shared-name"})
	if err != nil {
		t.Fatalf("same served name across tenants: %v", err)
	}
	if rows, err := st.DeploymentsByServedNameForTenant("shared-name", defaultTenant.ID); err != nil || len(rows) != 1 || rows[0].ID != first.ID {
		t.Fatalf("default route rows=%+v err=%v", rows, err)
	}
	if rows, err := st.DeploymentsByServedNameForTenant("shared-name", second.ID); err != nil || len(rows) != 1 || rows[0].ID != other.ID {
		t.Fatalf("second route rows=%+v err=%v", rows, err)
	}
	if err := st.DB().Model(&Deployment{}).Where("id = ?", first.ID).Update("tenant_id", 0).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateDeploymentTenantScope(st.DB()); !errors.Is(err, ErrTenantContextRequired) {
		t.Fatalf("unassigned deployment accepted: %v", err)
	}
	row, err := st.GetDeployment(first.ID)
	if err != nil || row.TenantID != 0 {
		t.Fatalf("migrated deployment=%+v err=%v", row, err)
	}
}

func TestModelTenantScopeAllowsSameArtifactPerTenantAndHidesFiles(t *testing.T) {
	st, err := Open("file:model-tenant-scope-test?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, _, _, err := st.EnsureAdmin("admin", "aiseed-test-password-2026"); err != nil {
		t.Fatal(err)
	}
	var first Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&first).Error; err != nil {
		t.Fatal(err)
	}
	second := Tenant{Slug: "model-second", Name: "Second", Status: TenantStatusActive}
	if err := st.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	one, err := st.UpsertModel(&Model{TenantID: first.ID, Source: "huggingface", SourceID: "Acme/Same", Revision: "main"})
	if err != nil {
		t.Fatal(err)
	}
	two, err := st.UpsertModel(&Model{TenantID: second.ID, Source: "huggingface", SourceID: "Acme/Same", Revision: "main"})
	if err != nil {
		t.Fatalf("same artifact across tenants: %v", err)
	}
	if one.ID == two.ID || one.TenantID == two.TenantID {
		t.Fatalf("models did not remain tenant-scoped: one=%+v two=%+v", one, two)
	}
	if _, err := st.GetModelForTenant(two.ID, first.ID); err != ErrNotFound {
		t.Fatalf("cross-tenant model read err=%v, want not found", err)
	}
	if got, err := st.ListModelsForTenant(first.ID); err != nil || len(got) != 1 || got[0].ID != one.ID {
		t.Fatalf("first models=%+v err=%v", got, err)
	}
	if got, err := st.ListModelsForTenant(second.ID); err != nil || len(got) != 1 || got[0].ID != two.ID {
		t.Fatalf("second models=%+v err=%v", got, err)
	}
	if _, err := st.UpsertModelFile(&ModelFile{ModelID: two.ID, Path: "Acme/Same"}); err != nil {
		t.Fatal(err)
	}
	if files, err := st.ModelFilesForModelForTenant(two.ID, first.ID); err != nil || len(files) != 0 {
		t.Fatalf("cross-tenant model files=%+v err=%v", files, err)
	}
	if files, err := st.ModelFilesForModelForTenant(two.ID, second.ID); err != nil || len(files) != 1 {
		t.Fatalf("second model files=%+v err=%v", files, err)
	}
}

func TestBatchTenantInitializationRefusesToInferOwnershipFromAPIKey(t *testing.T) {
	st, err := Open("file:batch-tenant-migration-test?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, _, _, err := st.EnsureAdmin("admin", "aiseed-test-password-2026"); err != nil {
		t.Fatal(err)
	}
	var tenant Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	key, err := st.CreateAPIKeyForTenant("batch-key", 1, tenant.ID)
	if err != nil {
		t.Fatal(err)
	}
	identity, ok := st.ResolveAPIKey(key)
	if !ok {
		t.Fatal("created API key did not resolve")
	}
	if err := st.DB().Model(&BatchFile{}).Create(map[string]any{"id": "legacy-batch-file", "tenant_id": 0, "user_id": 1, "api_key_id": identity.KeyID, "purpose": BatchFilePurposeInput, "filename": "in.jsonl"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Model(&Batch{}).Create(map[string]any{"id": "legacy-batch", "tenant_id": 0, "user_id": 1, "api_key_id": identity.KeyID, "endpoint": "/v1/chat/completions", "input_file_id": "legacy-batch-file", "completion_window": "24h", "status": BatchValidating, "expires_at": time.Now().Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateBatchTenantScope(st.DB()); !errors.Is(err, ErrTenantContextRequired) {
		t.Fatalf("unassigned batch accepted: %v", err)
	}
	var row Batch
	err = st.DB().First(&row, "id = ?", "legacy-batch").Error
	if err != nil || row.TenantID != 0 {
		t.Fatalf("batch=%+v err=%v", row, err)
	}
	var file BatchFile
	err = st.DB().First(&file, "id = ?", "legacy-batch-file").Error
	if err != nil || file.TenantID != 0 {
		t.Fatalf("file=%+v err=%v", file, err)
	}
}

func TestBenchmarkTenantScopeHidesRunsAndPoints(t *testing.T) {
	st, err := Open("file:benchmark-tenant-scope-test?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, _, _, err := st.EnsureAdmin("admin", "aiseed-test-password-2026"); err != nil {
		t.Fatal(err)
	}
	var first Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&first).Error; err != nil {
		t.Fatal(err)
	}
	second := Tenant{Slug: "benchmark-second", Name: "Second", Status: TenantStatusActive}
	if err := st.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	one, err := st.CreateBenchmarkRun(&BenchmarkRun{TenantID: first.ID, Name: "first", State: "done"}, BenchmarkConflictStart)
	if err != nil {
		t.Fatal(err)
	}
	two, err := st.CreateBenchmarkRun(&BenchmarkRun{TenantID: second.ID, Name: "second", State: "done"}, BenchmarkConflictStart)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertBenchmarkPoint(&BenchmarkPoint{RunID: two.ID, Seq: 1, State: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetBenchmarkRunForTenant(two.ID, first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant run = %v", err)
	}
	if rows, err := st.ListBenchmarkRunsForTenant(first.ID); err != nil || len(rows) != 1 || rows[0].ID != one.ID {
		t.Fatalf("first runs=%+v err=%v", rows, err)
	}
	if points, err := st.ListBenchmarkPointsForTenant(two.ID, first.ID); err != nil || len(points) != 0 {
		t.Fatalf("cross-tenant points=%+v err=%v", points, err)
	}
	if err := st.SetBenchmarkPointDetailForTenant(two.ID, 1, "/tmp/tenant-a-must-not-write", first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant detail write err=%v, want not found", err)
	}
	if err := st.DeleteBenchmarkRunForTenant(two.ID, first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant delete err=%v, want not found", err)
	}
	active, err := st.CreateBenchmarkRun(&BenchmarkRun{TenantID: second.ID, Name: "active-second", State: "running"}, BenchmarkConflictStart)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CancelBenchmarkRunForTenant(active.ID, first.ID, "cross-tenant cancel"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant cancel err=%v, want not found", err)
	}
	got, err := st.GetBenchmarkRun(active.ID)
	if err != nil || got.State != "running" {
		t.Fatalf("cross-tenant cancel changed run=%+v err=%v", got, err)
	}
}
