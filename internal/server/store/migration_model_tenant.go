package store

import "gorm.io/gorm"

// migrateModelTenantScope creates tenant-local model identities. ModelFile
// ownership derives from model_id rather than a duplicate tenant column.
func migrateModelTenantScope(db *gorm.DB) error {
	if err := db.AutoMigrate(&Model{}); err != nil {
		return err
	}
	if err := requireTenantOwnedRows(db, &Model{}); err != nil {
		return err
	}
	if err := db.Exec("DROP INDEX IF EXISTS idx_model_source_id_casefold").Error; err != nil {
		return err
	}
	return db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_model_source_id_casefold
		ON models(tenant_id, lower(source), lower(source_id), revision, artifact_subfolder)`).Error
}
