package store

import "gorm.io/gorm"

// migrateTerminalTenantScope initializes terminal session ownership. Missing tenant
// ownership is an error; initialization never assigns existing rows to a tenant.
func migrateTerminalTenantScope(db *gorm.DB) error {
	if err := db.AutoMigrate(&TerminalSession{}); err != nil {
		return err
	}
	// The tenant-prefixed index replaces this global index. AutoMigrate does
	// not remove indexes that are no longer declared by the entity.
	if db.Migrator().HasIndex(&TerminalSession{}, "idx_terminal_sessions_started_at") {
		if err := db.Migrator().DropIndex(&TerminalSession{}, "idx_terminal_sessions_started_at"); err != nil {
			return err
		}
	}
	return requireTenantOwnedRows(db, &TerminalSession{})
}
