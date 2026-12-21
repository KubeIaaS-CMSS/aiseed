package store

import "gorm.io/gorm"

// addAIConfigModelSources records whether an assistant backend is an external
// integration or an AISeed inference deployment. Existing rows are external;
// no secret or endpoint is copied during this migration.
func addAIConfigModelSources(db *gorm.DB) error {
	if !db.Migrator().HasTable(&AIConfig{}) {
		return nil
	}
	for _, column := range []string{"Source", "DeploymentID"} {
		if db.Migrator().HasColumn(&AIConfig{}, column) {
			continue
		}
		if err := db.Migrator().AddColumn(&AIConfig{}, column); err != nil {
			return err
		}
	}
	if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_ai_configs_deployment_id ON ai_configs (deployment_id)").Error; err != nil {
		return err
	}
	return db.Exec("UPDATE ai_configs SET source = ? WHERE source IS NULL OR source = ''", AIConfigSourceExternal).Error
}
