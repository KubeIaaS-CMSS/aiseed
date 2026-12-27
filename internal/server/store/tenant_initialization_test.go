package store

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/bus"
)

func TestNewPlatformResourcesRequireExplicitTenantGrants(t *testing.T) {
	st := newTestStore(t)
	var tenant Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode("ungranted-node", HashToken("ungranted-node"), "ungranted")
	if err != nil {
		t.Fatal(err)
	}
	storage, err := st.CreateStorage(&Storage{Name: "ungranted-storage", Type: proto.StorageLocal, Enabled: true, Path: "/models"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, resource := range []struct {
		kind string
		id   uint
	}{{ResourceTypeNode, node.ID}, {ResourceTypeStorage, storage.ID}} {
		for _, action := range []string{GrantActionRead, GrantActionUse, GrantActionManage, GrantActionTerminal} {
			ok, err := st.TenantHasResourceAction(tenant.ID, resource.kind, resource.id, action, time.Now().UTC())
			if err != nil || ok {
				t.Errorf("implicit default tenant grant: resource=%s action=%s allowed=%v err=%v", resource.kind, action, ok, err)
			}
		}
	}
	if rows, err := st.FreshFleetNodesForTenant(tenant.ID); err != nil || len(rows) != 0 {
		t.Fatalf("ungranted nodes visible: %+v, %v", rows, err)
	}
	if _, err := st.NodeWithGPUsForTenant(node.UUID, tenant.ID, GrantActionUse); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ungranted node usable: %v", err)
	}
	if _, err := st.StorageByIDForTenant(storage.ID, tenant.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ungranted storage visible: %v", err)
	}
	if _, err := st.GrantTenantResource(tenant.ID, node.ID, 1, ResourceTypeNode, []string{GrantActionRead, GrantActionUse}, time.Now().UTC(), nil); err != nil {
		t.Fatal(err)
	}
	if got, err := st.NodeWithGPUsForTenant(node.UUID, tenant.ID, GrantActionUse); err != nil || got.ID != node.ID {
		t.Fatalf("explicit node grant unusable: %+v, %v", got, err)
	}
	if ok, err := st.TenantHasResourceAction(tenant.ID, ResourceTypeNode, node.ID, GrantActionTerminal, time.Now().UTC()); err != nil || ok {
		t.Fatalf("read/use grant acquired terminal access: %v, %v", ok, err)
	}
}

func TestOpenRejectsSingleTenantDatabaseWithoutChangingFiles(t *testing.T) {
	for _, versioned := range []bool{false, true} {
		for _, opener := range []string{"store", "runtime", "offline"} {
			t.Run(opener+map[bool]string{false: "/unversioned", true: "/versioned"}[versioned], func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "aiseed.db")
				db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
				if err != nil {
					t.Fatal(err)
				}
				pool, err := db.DB()
				if err != nil {
					t.Fatal(err)
				}
				if err := db.Exec("CREATE TABLE nodes (id INTEGER PRIMARY KEY, uuid TEXT)").Error; err != nil {
					t.Fatal(err)
				}
				if err := db.Exec("INSERT INTO nodes (id, uuid) VALUES (1, 'preserve-old-node')").Error; err != nil {
					t.Fatal(err)
				}
				if versioned {
					if err := db.AutoMigrate(&SchemaMigration{}); err != nil {
						t.Fatal(err)
					}
					if err := db.Create(&SchemaMigration{Version: 265, Name: "single-tenant-fixture"}).Error; err != nil {
						t.Fatal(err)
					}
				}
				if err := pool.Close(); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(path, 0640); err != nil {
					t.Fatal(err)
				}
				before, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				var st *Store
				switch opener {
				case "store":
					st, err = Open(path, bus.New())
				case "runtime":
					st, err = OpenRuntime(context.Background(), path, bus.New(), RuntimeBackend{})
				case "offline":
					st, err = OpenRuntimeForMigration(context.Background(), path, bus.New(), RuntimeBackend{})
				}
				if st != nil {
					_ = st.Close()
				}
				if st != nil || !errors.Is(err, ErrSchemaIncompatible) {
					t.Fatalf("old database admitted: store=%v err=%v", st != nil, err)
				}
				after, readErr := os.ReadFile(path)
				if readErr != nil || !bytes.Equal(before, after) {
					t.Fatalf("rejected database content changed: %v", readErr)
				}
				afterInfo, statErr := os.Stat(path)
				if statErr != nil {
					t.Fatal(statErr)
				}
				if afterInfo.Mode() != info.Mode() || !afterInfo.ModTime().Equal(info.ModTime()) {
					t.Fatal("rejected database metadata changed")
				}
				for _, suffix := range []string{"-wal", "-shm", "-journal"} {
					if _, err := os.Stat(path + suffix); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("rejected database created sidecar %s: %v", suffix, err)
					}
				}
			})
		}
	}
}

func TestFreshSchemaFailureRollsBackEarlierStepsAndCanRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "initialization.db")
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	want := errors.New("injected initialization failure")
	steps := []migration{
		{Version: 1, Name: "first-table", Apply: func(tx *gorm.DB) error { return tx.Exec("CREATE TABLE first_table (id INTEGER PRIMARY KEY)").Error }},
		{Version: 2, Name: "second-table", Apply: func(tx *gorm.DB) error {
			if err := tx.Exec("CREATE TABLE second_table (id INTEGER PRIMARY KEY)").Error; err != nil {
				return err
			}
			return want
		}},
	}
	if err := migrateDB(db, steps); !errors.Is(err, want) {
		t.Fatalf("initialization err=%v", err)
	}
	if empty, err := databaseIsEmpty(db); err != nil || !empty {
		t.Fatalf("partial initialization survived: empty=%v err=%v", empty, err)
	}
	if err := pool.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err = db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	steps[1].Apply = func(tx *gorm.DB) error { return tx.Exec("CREATE TABLE second_table (id INTEGER PRIMARY KEY)").Error }
	for i := 0; i < 2; i++ {
		if err := migrateDB(db, steps); err != nil {
			t.Fatalf("restart %d: %v", i, err)
		}
	}
	for _, table := range []string{"schema_migrations", "first_table", "second_table"} {
		if !db.Migrator().HasTable(table) {
			t.Fatalf("missing initialized table %s", table)
		}
	}
	var count int64
	if err := db.Model(&SchemaMigration{}).Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("markers=%d err=%v", count, err)
	}
}

func TestFreshTenantInstallationReopensWithoutDuplicatingIdentityOrGrants(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aiseed.db")
	var tenantID, userID uint
	for attempt := 0; attempt < 2; attempt++ {
		st, err := Open(path, bus.New())
		if err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := st.EnsureAdmin("admin", "aiseed-test-password-2026"); err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		var tenants []Tenant
		var memberships []TenantMembership
		if err := st.DB().Find(&tenants).Error; err != nil {
			t.Fatal(err)
		}
		if err := st.DB().Find(&memberships).Error; err != nil {
			t.Fatal(err)
		}
		if len(tenants) != 1 || len(memberships) != 1 {
			t.Fatalf("attempt %d: tenants=%d memberships=%d", attempt, len(tenants), len(memberships))
		}
		if attempt == 0 {
			tenantID, userID = tenants[0].ID, memberships[0].UserID
		}
		if tenants[0].ID != tenantID || memberships[0].TenantID != tenantID || memberships[0].UserID != userID {
			t.Fatalf("attempt %d changed identity root", attempt)
		}
		version, err := st.CurrentMigration()
		if err != nil || version != LatestMigration() {
			t.Fatalf("schema version=%d err=%v", version, err)
		}
		if rows, err := st.ListTenantResourceGrants(tenantID, ResourceTypeStorage); err != nil || len(rows) != 1 || rows[0].ResourceID != st.DefaultLocalStorageID() {
			t.Fatalf("initialization default storage grant: rows=%+v err=%v", rows, err)
		}
		if rows, err := st.ListTenantResourceGrants(tenantID, ResourceTypeNode); err != nil || len(rows) != 0 {
			t.Fatalf("initialization unexpectedly granted nodes: count=%d err=%v", len(rows), err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestResourceGrantInitializationDoesNotRecreateRevokedPermissions(t *testing.T) {
	st := newTestStore(t)
	var tenant Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode("revoked-initialization", HashToken("revoked-initialization"), "revoked")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.GrantTenantResource(tenant.ID, node.ID, 1, ResourceTypeNode, []string{GrantActionRead}, time.Now().UTC(), nil); err != nil {
		t.Fatal(err)
	}
	if err := st.RevokeTenantResource(tenant.ID, node.ID, ResourceTypeNode); err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := migrateTenantResourceGrants(st.DB()); err != nil {
			t.Fatal(err)
		}
		if err := migrateClusterResourceGrants(st.DB()); err != nil {
			t.Fatal(err)
		}
	}
	if rows, err := st.ListTenantResourceGrants(tenant.ID, ResourceTypeNode); err != nil || len(rows) != 0 {
		t.Fatalf("revoked permissions resurrected: count=%d err=%v", len(rows), err)
	}
	var grant TenantResourceGrant
	if err := st.DB().Where("tenant_id = ? AND resource_type = ? AND resource_id = ?", tenant.ID, ResourceTypeNode, node.ID).First(&grant).Error; err != nil || grant.Status != GrantStatusRevoked {
		t.Fatalf("revoked grant lost: %+v err=%v", grant, err)
	}
}

func TestResourceGrantInitializationDoesNotRecreateRevokedDefaultStorage(t *testing.T) {
	st := newTestStore(t)
	tenant, err := st.DefaultTenant()
	if err != nil {
		t.Fatal(err)
	}
	storageID := st.DefaultLocalStorageID()
	if err := st.RevokeTenantResource(tenant.ID, storageID, ResourceTypeStorage); err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := migrateTenantResourceGrants(st.DB()); err != nil {
			t.Fatal(err)
		}
	}
	if rows, err := st.ListTenantResourceGrants(tenant.ID, ResourceTypeStorage); err != nil || len(rows) != 0 {
		t.Fatalf("revoked default storage grant resurrected: rows=%+v err=%v", rows, err)
	}
	var grant TenantResourceGrant
	if err := st.DB().Where("tenant_id = ? AND resource_type = ? AND resource_id = ?", tenant.ID, ResourceTypeStorage, storageID).First(&grant).Error; err != nil || grant.Status != GrantStatusRevoked {
		t.Fatalf("revoked storage grant lost: %+v err=%v", grant, err)
	}
}

func TestTenantResourceGrantMigrationRequiresProductionPrerequisiteTables(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:tenant-resource-grants-missing-prerequisites?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&TenantResourceGrant{}); err != nil {
		t.Fatal(err)
	}
	if err := migrateTenantResourceGrants(db); err == nil {
		t.Fatal("migration accepted an incomplete production schema")
	}
}

func TestBootstrapAccountAndMembershipRollBackTogether(t *testing.T) {
	st := newTestStore(t)
	if err := st.DB().Exec("CREATE TRIGGER reject_bootstrap_membership BEFORE INSERT ON tenant_memberships BEGIN SELECT RAISE(ABORT, 'injected membership failure'); END").Error; err != nil {
		t.Fatal(err)
	}
	if _, _, created, err := st.EnsureAdmin("admin", "aiseed-test-password-2026"); err == nil || created {
		t.Fatalf("failed membership accepted: created=%v err=%v", created, err)
	}
	for _, model := range []any{&User{}, &TenantMembership{}} {
		var count int64
		if err := st.DB().Model(model).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("partial bootstrap %T: count=%d err=%v", model, count, err)
		}
	}
	if err := st.DB().Exec("DROP TRIGGER reject_bootstrap_membership").Error; err != nil {
		t.Fatal(err)
	}
	if _, _, created, err := st.EnsureAdmin("admin", "aiseed-test-password-2026"); err != nil || !created {
		t.Fatalf("bootstrap retry: created=%v err=%v", created, err)
	}
	memberships, err := st.ListTenantMemberships(1)
	if err != nil || len(memberships) != 1 || memberships[0].Role != TenantRoleAdmin {
		t.Fatalf("retry membership=%+v err=%v", memberships, err)
	}
}
