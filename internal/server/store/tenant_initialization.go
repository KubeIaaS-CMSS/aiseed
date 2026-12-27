package store

import (
	"errors"
	"fmt"
	"net/url"
	"os"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	tenantIdentityMigrationVersion = 266
	tenantIdentityMigrationName    = "tenant_identity_and_memberships"
)

// ValidateTenantDatabase checks the installation format before startup writes
// credentials or unpacks agents. OpenWith repeats the check under its file
// reservation. Existing in-process connections are reused so this inspection
// never closes an unrelated descriptor and releases their SQLite locks.
func ValidateTenantDatabase(dsn string) error {
	path, err := DatabaseFilePath(dsn)
	if err != nil || path == "" {
		return err
	}
	databaseFiles.Lock()
	defer databaseFiles.Unlock()
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for owner, use := range databaseFiles.uses {
		if !os.SameFile(info, use.info) {
			continue
		}
		// Store fields may still be initializing. Only closing stores have
		// finished publishing both pools (see releaseDatabase).
		if use.closing && !hasDatabaseConnections(owner) {
			delete(databaseFiles.uses, owner)
			continue
		}
		if use.db == nil {
			return errors.New("database initialization is in progress; retry startup after it finishes")
		}
		return checkTenantDatabase(use.db)
	}
	return checkTenantDatabaseFile(path)
}

// checkTenantDatabaseFile runs before permission repair and writer pragmas.
// Its caller must ensure no Store in this process holds this inode: closing
// an unrelated SQLite descriptor would release that Store's POSIX locks.
func checkTenantDatabaseFile(path string) (resultErr error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("database must be a regular file: %s", path)
	}
	if info.Size() == 0 {
		return nil
	}
	// Build a fresh URI from the parsed filename. Caller-supplied DSN pragmas
	// must not turn this inspection into a journal-mode or schema write.
	dsn := "file:" + (&url.URL{Path: path}).EscapedPath() + "?mode=ro&_pragma=query_only(1)"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		return fmt.Errorf("inspect database before initialization: %w", err)
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, pool.Close()) }()
	return checkTenantDatabase(db)
}

// checkTenantDatabase accepts an empty schema or an established tenant
// identity root. Old single-tenant databases are never upgraded (ADR 0103).
func checkTenantDatabase(db *gorm.DB) error {
	if err := checkKnownSchema(db, true); err != nil {
		return err
	}
	empty, err := databaseIsEmpty(db)
	if err != nil || empty {
		return err
	}
	incompatible := fmt.Errorf("%w: a new tenant installation requires an empty data directory; preserve the existing database and re-enroll nodes and recreate resources in the new installation", ErrSchemaIncompatible)
	if !db.Migrator().HasTable(&SchemaMigration{}) {
		return incompatible
	}
	var markers int64
	if err := db.Model(&SchemaMigration{}).Where("version = ? AND name = ?", tenantIdentityMigrationVersion, tenantIdentityMigrationName).Count(&markers).Error; err != nil {
		return err
	}
	if markers != 1 || !db.Migrator().HasTable(&Tenant{}) || !db.Migrator().HasTable(&TenantMembership{}) || !db.Migrator().HasTable(&ManagementSession{}) {
		return incompatible
	}
	return nil
}

// requireTenantOwnedRows validates existing rows without guessing ownership.
// A failed schema step rolls back with its marker instead of adopting rows
// into the default tenant.
func requireTenantOwnedRows(db *gorm.DB, models ...any) error {
	for _, model := range models {
		var invalid int64
		if err := db.Model(model).Where("tenant_id IS NULL OR tenant_id = 0").Count(&invalid).Error; err != nil {
			return err
		}
		if invalid != 0 {
			return fmt.Errorf("%T has rows without tenant ownership: %w", model, ErrTenantContextRequired)
		}
	}
	return nil
}
