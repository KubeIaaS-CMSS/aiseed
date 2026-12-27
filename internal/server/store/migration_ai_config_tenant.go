package store

import "gorm.io/gorm"

// migrateAIConfigTenantScope initializes tenant-owned integrations and the
// per-tenant default constraint. Configuration ownership must be explicit.
func migrateAIConfigTenantScope(db *gorm.DB) error {
	if err := db.AutoMigrate(&AIConfig{}); err != nil {
		return err
	}
	if err := requireTenantOwnedRows(db, &AIConfig{}); err != nil {
		return err
	}
	if err := db.Exec("DROP INDEX IF EXISTS idx_ai_configs_single_default").Error; err != nil {
		return err
	}
	return db.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_ai_configs_tenant_default ON ai_configs (tenant_id, is_default) WHERE is_default = 1").Error
}
