package store

import (
	"errors"
	"fmt"

	"gorm.io/gorm"
)

// ErrSchemaIncompatible reports a database image this executable cannot read.
var ErrSchemaIncompatible = errors.New("database schema is not compatible with this executable")

// checkKnownSchema rejects newer databases before migrations or defaults can
// mutate them. An older executable is not a rollback procedure for a newer
// schema.
func checkKnownSchema(db *gorm.DB, allowUnversioned bool) error {
	var exists int
	if err := db.Raw("SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = 'schema_migrations'").Row().Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		if allowUnversioned {
			return nil
		}
		var objects int
		if err := db.Raw("SELECT count(*) FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*'").Row().Scan(&objects); err != nil {
			return err
		}
		if objects != 0 {
			return errors.New("nonempty database has no schema version; explicit import or recovery is required")
		}
		return nil
	}
	var current int
	if err := db.Raw("SELECT COALESCE(MAX(version), 0) FROM schema_migrations").Row().Scan(&current); err != nil {
		return err
	}
	var supported int
	for _, migration := range migrations {
		if migration.Version > supported {
			supported = migration.Version
		}
	}
	if current > supported {
		return fmt.Errorf("%w: database schema %d is newer than supported version %d; use a compatible server or explicit backup recovery", ErrSchemaIncompatible, current, supported)
	}
	return nil
}
