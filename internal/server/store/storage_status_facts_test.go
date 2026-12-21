package store

import (
	"errors"
	"fmt"
	"gorm.io/gorm"
	"testing"
)

func TestStorageStatusFactsReadsEachTableOnceAndGroupsByStorage(t *testing.T) {
	st := newTestStore(t)
	for i := 0; i < 30; i++ {
		storage := Storage{Name: fmt.Sprintf("s-%d", i), Type: "nfs", Enabled: true}
		if err := st.DB().Create(&storage).Error; err != nil {
			t.Fatal(err)
		}
		node := Node{UUID: fmt.Sprintf("n-%d", i), State: NodeStateOnline}
		if err := st.DB().Create(&node).Error; err != nil {
			t.Fatal(err)
		}
		if err := st.DB().Create(&StorageNode{StorageID: storage.ID, NodeID: node.ID}).Error; err != nil {
			t.Fatal(err)
		}
		if err := st.DB().Create(&StorageNodeState{StorageID: storage.ID, NodeID: node.ID, State: "ready"}).Error; err != nil {
			t.Fatal(err)
		}
	}
	reads := map[string]int{}
	name := "test:storage-fact-reads"
	if err := st.DB().Callback().Query().After("gorm:query").Register(name, func(tx *gorm.DB) { reads[tx.Statement.Table]++ }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.DB().Callback().Query().Remove(name) })
	facts, err := st.StorageStatusFacts()
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.Storages) < 30 || len(facts.Nodes) != 30 || len(facts.Targets) != 30 || len(facts.States) != 30 {
		t.Fatalf("incomplete facts %+v", facts)
	}
	for _, table := range []string{"storages", "nodes", "storage_nodes", "storage_node_states"} {
		if reads[table] != 1 {
			t.Fatalf("%s read %d times", table, reads[table])
		}
	}
	sentinel := errors.New("mount state unavailable")
	fail := "test:storage-fact-failure"
	if err := st.DB().Callback().Query().Before("gorm:query").Register(fail, func(tx *gorm.DB) {
		if tx.Statement.Table == "storage_node_states" {
			tx.AddError(sentinel)
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.DB().Callback().Query().Remove(fail) })
	if _, err := st.StorageStatusFacts(); !errors.Is(err, sentinel) {
		t.Fatalf("read failure = %v", err)
	}
}
