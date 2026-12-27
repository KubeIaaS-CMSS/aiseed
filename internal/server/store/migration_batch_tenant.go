package store

import "gorm.io/gorm"

// migrateBatchTenantScope initializes tenant-owned jobs and files. Ownership
// must be supplied by their creation path, never inferred during initialization.
func migrateBatchTenantScope(db *gorm.DB) error {
	if err := db.AutoMigrate(&BatchFile{}, &Batch{}); err != nil {
		return err
	}
	return requireTenantOwnedRows(db, &BatchFile{}, &Batch{})
}

// The original indexes contained only tenant_id, leaving every page to
// sort that tenant's full history. Rebuild from the entity definitions.
func migrateBatchTenantPageIndexes(tx *gorm.DB) error {
	for _, idx := range []struct {
		model any
		name  string
	}{
		{&Batch{}, "idx_batches_tenant_created"},
		{&BatchFile{}, "idx_batch_files_tenant_created"},
	} {
		m := tx.Migrator()
		if m.HasIndex(idx.model, idx.name) {
			if err := m.DropIndex(idx.model, idx.name); err != nil {
				return err
			}
		}
		if err := m.CreateIndex(idx.model, idx.name); err != nil {
			return err
		}
	}
	return nil
}
