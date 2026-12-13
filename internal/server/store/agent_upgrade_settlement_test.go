package store

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestAgentUpgradeSettlementIndexMigrationIsAtomicAndIdempotent(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	// This is the old schema, before the new index existed.
	if err := db.Exec("CREATE TABLE agent_upgrade_items (id integer PRIMARY KEY, run_id integer, finished_at datetime)").Error; err != nil {
		t.Fatal(err)
	}
	injected := errors.New("after index")
	m := migration{Version: 263, Name: "agent_upgrade_settlement_index", Apply: func(tx *gorm.DB) error {
		if err := addAgentUpgradeSettlementIndex(tx); err != nil {
			return err
		}
		return injected
	}}
	if err := applyMigration(db, m); !errors.Is(err, injected) {
		t.Fatalf("migration=%v", err)
	}
	if db.Migrator().HasIndex(&AgentUpgradeItem{}, "idx_agent_upgrade_settled") {
		t.Fatal("index escaped rollback")
	}
	var markers int64
	if err := db.Model(&SchemaMigration{}).Where("version = ?", 263).Count(&markers).Error; err != nil || markers != 0 {
		t.Fatal("marker escaped rollback")
	}
	m.Apply = addAgentUpgradeSettlementIndex
	for i := 0; i < 2; i++ {
		if err := migrateDB(db, []migration{m}); err != nil {
			t.Fatal(err)
		}
	}
	var cols []struct{ Name string }
	if err := db.Raw("PRAGMA index_info(idx_agent_upgrade_settled)").Scan(&cols).Error; err != nil {
		t.Fatal(err)
	}
	if len(cols) != 3 || cols[0].Name != "run_id" || cols[1].Name != "finished_at" || cols[2].Name != "id" {
		t.Fatalf("columns=%v", cols)
	}
	if err := db.Model(&SchemaMigration{}).Where("version = ?", 263).Count(&markers).Error; err != nil || markers != 1 {
		t.Fatalf("markers=%d err=%v", markers, err)
	}
}

func TestAgentUpgradeLatestSettledUsesCompletionOrderAndIndex(t *testing.T) {
	st := newTestStore(t)
	base := time.Now().UTC()
	for n := 0; n < 100; n++ {
		started, finished := base.Add(time.Duration(100-n)*time.Minute), base.Add(time.Duration(n)*time.Minute)
		item := AgentUpgradeItem{RunID: 1, NodeUUID: fmt.Sprint(n), Phase: "unconfirmed", StartedAt: &started, FinishedAt: &finished}
		if err := st.DB().Create(&item).Error; err != nil {
			t.Fatal(err)
		}
	}
	later := base.Add(1000 * time.Minute)
	for _, item := range []AgentUpgradeItem{
		{RunID: 2, NodeUUID: "other-run", Phase: "succeeded", StartedAt: &base, FinishedAt: &later},
		{RunID: 1, NodeUUID: "never-started", Phase: "cancelled", FinishedAt: &later},
		{RunID: 1, NodeUUID: "still-active", Phase: "waiting_registration", StartedAt: &base},
	} {
		if err := st.DB().Create(&item).Error; err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.AgentUpgradeLatestSettled(1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].NodeUUID != "99" || got[1].NodeUUID != "98" {
		t.Fatalf("latest=%v", got)
	}
	var plan []struct{ Detail string }
	if err := st.DB().Raw("EXPLAIN QUERY PLAN SELECT * FROM agent_upgrade_items WHERE run_id = ? AND started_at IS NOT NULL AND finished_at IS NOT NULL AND phase NOT IN ('queued','draining','transferring','waiting_registration','observing_recovery') ORDER BY finished_at DESC,id DESC LIMIT 2", 1).Scan(&plan).Error; err != nil {
		t.Fatal(err)
	}
	joined := ""
	for _, row := range plan {
		joined += row.Detail + "\n"
	}
	if !strings.Contains(joined, "idx_agent_upgrade_settled") || strings.Contains(joined, "TEMP B-TREE") {
		t.Fatalf("unbounded history sort:\n%s", joined)
	}
}
