package store

import (
	"errors"
	"testing"

	"gorm.io/gorm"
)

func TestAIConfigModelSourcesMigration(t *testing.T) {
	m := migrationByName(t, "ai_config_model_sources")
	rows := `INSERT INTO ai_configs (id, name, preset, base_url, api_key, model, is_default) VALUES (1, 'old', 'deepseek', 'https://api.deepseek.com/v1', 'enc:v1:x', 'deepseek', 1)`
	db := openBeforeSingleDefault(t, "ai-model-sources", rows)
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{"Source", "DeploymentID"} {
		if !db.Migrator().HasColumn(&AIConfig{}, column) {
			t.Fatalf("ai_configs.%s missing", column)
		}
	}
	var row AIConfig
	if err := db.First(&row, 1).Error; err != nil {
		t.Fatal(err)
	}
	if row.Source != AIConfigSourceExternal || row.DeploymentID != nil || row.BaseURL == "" || row.APIKey != "enc:v1:x" {
		t.Fatalf("migrated row = %+v", row)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("not idempotent: %v", err)
	}

	rollback := openBeforeSingleDefault(t, "ai-model-sources-rollback", rows)
	want := errors.New("injected failure")
	if err := applyMigration(rollback, migration{Version: m.Version, Name: m.Name, Apply: func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return want
	}}); !errors.Is(err, want) {
		t.Fatalf("error = %v", err)
	}
	if rollback.Migrator().HasColumn(&AIConfig{}, "Source") || rollback.Migrator().HasColumn(&AIConfig{}, "DeploymentID") {
		t.Fatal("model source columns survived the failed migration")
	}
	var indexes []struct{ Name string }
	if err := rollback.Raw("PRAGMA index_list(ai_configs)").Scan(&indexes).Error; err != nil {
		t.Fatal(err)
	}
	for _, index := range indexes {
		if index.Name == "idx_ai_configs_deployment_id" {
			t.Fatal("model source index survived the failed migration")
		}
	}
}
