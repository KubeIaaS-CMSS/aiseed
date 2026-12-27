package store

import (
	"errors"
	"testing"

	"gorm.io/gorm"
)

func TestAIConfigsAreTenantOwnedIncludingDefaultPromotion(t *testing.T) {
	st := newTestStore(t)
	a, err := ensureDefaultTenant(st.DB())
	if err != nil {
		t.Fatal(err)
	}
	b := Tenant{Slug: "ai-second", Name: "Second", Status: TenantStatusActive}
	if err := st.DB().Create(&b).Error; err != nil {
		t.Fatal(err)
	}
	create := func(tenant uint, name string) *AIConfig {
		t.Helper()
		row, err := st.CreateAIConfigForTenant(tenant, &AIConfig{Name: name, APIKey: "private-" + name})
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	a1 := create(a.ID, "same")
	a2 := create(a.ID, "replacement")
	b1 := create(b.ID, "same")
	unassigned := AIConfig{Name: "unassigned", APIKey: "unassigned-secret"}
	if err := st.DB().Create(&unassigned).Error; err != nil {
		t.Fatal(err)
	}
	assertDefault := func(tenant, want uint) {
		t.Helper()
		row, err := st.DefaultAIConfigForTenant(tenant)
		if want == 0 {
			if !errors.Is(err, ErrNotFound) {
				t.Fatalf("tenant %d default=%+v err=%v", tenant, row, err)
			}
		} else if err != nil || row.ID != want {
			t.Fatalf("tenant %d default=%+v err=%v want=%d", tenant, row, err, want)
		}
	}
	for _, tc := range []struct {
		tenant uint
		ids    []uint
	}{{a.ID, []uint{a2.ID, a1.ID}}, {b.ID, []uint{b1.ID}}} {
		rows, err := st.ListAIConfigsForTenant(tc.tenant)
		if err != nil || len(rows) != len(tc.ids) {
			t.Fatalf("tenant %d rows=%+v err=%v", tc.tenant, rows, err)
		}
		for i, row := range rows {
			if row.ID != tc.ids[i] || row.TenantID != tc.tenant {
				t.Fatalf("foreign row: %+v", row)
			}
		}
		for _, id := range []uint{unassigned.ID, 99999} {
			if _, err := st.AIConfigByIDForTenant(id, tc.tenant); !errors.Is(err, ErrNotFound) {
				t.Fatalf("unassigned/missing %d: %v", id, err)
			}
		}
	}
	name, yes := "stolen", true
	if _, err := st.AIConfigByIDForTenant(b1.ID, a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign read: %v", err)
	}
	if _, err := st.UpdateAIConfigForTenant(b1.ID, a.ID, AIConfigPatch{Name: &name, IsDefault: &yes}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign update: %v", err)
	}
	if _, err := st.DeleteAIConfigForTenant(b1.ID, a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign delete: %v", err)
	}
	assertDefault(a.ID, a1.ID)
	assertDefault(b.ID, b1.ID)
	// Even the internal unscoped writer must change defaults only in the row's tenant.
	if _, err := st.UpdateAIConfig(a2.ID, AIConfigPatch{IsDefault: &yes}); err != nil {
		t.Fatal(err)
	}
	assertDefault(a.ID, a2.ID)
	assertDefault(b.ID, b1.ID)
	promoted, err := st.DeleteAIConfig(a2.ID)
	if err != nil || promoted != a1.ID {
		t.Fatalf("promotion=%d err=%v", promoted, err)
	}
	assertDefault(a.ID, a1.ID)
	assertDefault(b.ID, b1.ID)
	promoted, err = st.DeleteAIConfigForTenant(a1.ID, a.ID)
	if err != nil || promoted != 0 {
		t.Fatalf("last deletion promotion=%d err=%v", promoted, err)
	}
	assertDefault(a.ID, 0)
	assertDefault(b.ID, b1.ID)
	if row, err := st.AIConfigByIDForTenant(b1.ID, b.ID); err != nil || row.Name != "same" || row.APIKey != "private-same" {
		t.Fatalf("foreign mutation: %+v %v", row, err)
	}
}

func TestAIScopedOperationsRequireTenant(t *testing.T) {
	st := newTestStore(t)
	row, err := st.CreateAIConfig(&AIConfig{Name: "legacy-writer"})
	if err != nil || row.TenantID == 0 {
		t.Fatalf("create=%+v err=%v", row, err)
	}
	if _, err := st.ListAIConfigsForTenant(0); err == nil {
		t.Fatal("unscoped config listing accepted")
	}
	if _, err := st.ListAIDeploymentSourcesForTenant(0); err == nil {
		t.Fatal("unscoped deployment listing accepted")
	}
	if _, err := st.DefaultAIConfigForTenant(0); err == nil {
		t.Fatal("unscoped default accepted")
	}
	if _, err := st.AIConfigByIDForTenant(row.ID, 0); err == nil {
		t.Fatal("unscoped read accepted")
	}
	if _, err := st.CreateAIConfigForTenant(0, &AIConfig{Name: "invalid"}); err == nil {
		t.Fatal("unscoped create accepted")
	}
	if _, err := st.UpdateAIConfigForTenant(row.ID, 0, AIConfigPatch{}); err == nil {
		t.Fatal("unscoped update accepted")
	}
	if _, err := st.DeleteAIConfigForTenant(row.ID, 0); err == nil {
		t.Fatal("unscoped delete accepted")
	}
	if _, err := st.TerminalSessionsForTenant(0, 100); err == nil {
		t.Fatal("unscoped terminal listing accepted")
	}
}

func TestAIConfigTenantDefaultsRollBackTogether(t *testing.T) {
	st := newTestStore(t)
	first, err := st.CreateAIConfig(&AIConfig{Name: "first"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := st.CreateAIConfigForTenant(first.TenantID, &AIConfig{Name: "second"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Exec("CREATE TRIGGER reject_ai_default BEFORE UPDATE ON ai_configs WHEN NEW.name = 'second' AND NEW.is_default = 1 BEGIN SELECT RAISE(ABORT, 'injected promotion failure'); END").Error; err != nil {
		t.Fatal(err)
	}
	yes := true
	if _, err := st.UpdateAIConfigForTenant(second.ID, first.TenantID, AIConfigPatch{IsDefault: &yes}); err == nil {
		t.Fatal("update failure ignored")
	}
	if _, err := st.DeleteAIConfigForTenant(first.ID, first.TenantID); err == nil {
		t.Fatal("promotion failure ignored")
	}
	rows, err := st.ListAIConfigsForTenant(first.TenantID)
	if err != nil || len(rows) != 2 {
		t.Fatalf("deletion was not rolled back: %+v %v", rows, err)
	}
	got, err := st.DefaultAIConfigForTenant(first.TenantID)
	if err != nil || got.ID != first.ID {
		t.Fatalf("default was not rolled back: %+v %v", got, err)
	}
}

func TestAIConfigTenantMigrationSchemaMarkerAndRollback(t *testing.T) {
	m := migrationByName(t, "ai_config_tenant_scope")
	open := func(name string) *gorm.DB {
		t.Helper()
		db := openBeforeSingleDefault(t, name, `SELECT 1`)
		if err := db.AutoMigrate(&Tenant{}); err != nil {
			t.Fatal(err)
		}
		if _, err := ensureDefaultTenant(db); err != nil {
			t.Fatal(err)
		}
		if err := db.Exec("CREATE UNIQUE INDEX idx_ai_configs_single_default ON ai_configs (is_default) WHERE is_default = 1").Error; err != nil {
			t.Fatal(err)
		}
		return db
	}
	check := func(db *gorm.DB) {
		t.Helper()
		if !db.Migrator().HasColumn(&AIConfig{}, "TenantID") || !db.Migrator().HasIndex(&AIConfig{}, "idx_ai_configs_tenant_default") || db.Migrator().HasIndex(&AIConfig{}, "idx_ai_configs_single_default") {
			t.Fatal("wrong tenant schema/indexes")
		}
		var tenant Tenant
		if err := db.Where("slug = ?", defaultTenantSlug).First(&tenant).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&AIConfig{Name: "first", TenantID: tenant.ID, IsDefault: true}).Error; err != nil {
			t.Fatal(err)
		}
		var marker SchemaMigration
		if err := db.First(&marker, m.Version).Error; err != nil || marker.Name != m.Name {
			t.Fatalf("marker=%+v err=%v", marker, err)
		}
		// A second tenant may have a default; the same tenant cannot have two.
		if err := db.Create(&AIConfig{Name: "second", TenantID: tenant.ID + 1, IsDefault: true}).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&AIConfig{Name: "duplicate", TenantID: tenant.ID, IsDefault: true}).Error; err == nil {
			t.Fatal("duplicate default accepted")
		}
	}
	db := open("ai-tenant-migration")
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	check(db)
	rollback := open("ai-tenant-migration-rollback")
	injected := errors.New("injected migration failure")
	if err := applyMigration(rollback, migration{Version: m.Version, Name: m.Name, Apply: func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return injected
	}}); !errors.Is(err, injected) {
		t.Fatalf("migration error=%v", err)
	}
	if rollback.Migrator().HasColumn(&AIConfig{}, "TenantID") || rollback.Migrator().HasIndex(&AIConfig{}, "idx_ai_configs_tenant_default") || !rollback.Migrator().HasIndex(&AIConfig{}, "idx_ai_configs_single_default") {
		t.Fatal("schema did not roll back")
	}
	var markers int64
	if err := rollback.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&markers).Error; err != nil || markers != 0 {
		t.Fatalf("markers=%d err=%v", markers, err)
	}
	if err := migrateDB(rollback, []migration{m}); err != nil {
		t.Fatal(err)
	}
	check(rollback)
}
