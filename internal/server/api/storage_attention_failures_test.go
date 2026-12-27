package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestStorageAttentionPropagatesStatusReadFailures(t *testing.T) {
	for _, table := range []string{"nodes", "storage_nodes", "storage_node_states"} {
		t.Run(table, func(t *testing.T) {
			rig := newTokenRig(t)
			t.Cleanup(func() {
				if err := rig.st.Close(); err != nil {
					t.Error(err)
				}
			})
			node, err := rig.st.RegisterNode("attention-read-failure", store.HashToken("attention-read-failure"), "attention-read-failure")
			if err != nil {
				t.Fatal(err)
			}
			if err = rig.st.SetNodeState(node.UUID, store.NodeStateOnline); err != nil {
				t.Fatal(err)
			}
			tenant, err := rig.st.DefaultTenant()
			if err != nil {
				t.Fatal(err)
			}
			if _, err = rig.st.GrantTenantResource(tenant.ID, rig.st.DefaultLocalStorageID(), 0, store.ResourceTypeStorage, []string{store.GrantActionRead}, time.Time{}, nil); err != nil {
				t.Fatal(err)
			}
			if _, err = rig.st.GrantTenantResource(tenant.ID, node.ID, 0, store.ResourceTypeNode, []string{store.GrantActionRead}, time.Time{}, nil); err != nil {
				t.Fatal(err)
			}
			before := rig.do(rig.session, http.MethodGet, "/api/v1/storages?attention=problem", "")
			var baseline dto.List[dto.Storage]
			if err = json.Unmarshal(before.Body.Bytes(), &baseline); err != nil {
				t.Fatal(err)
			}
			if before.Code != http.StatusOK || len(baseline.Items) == 0 {
				t.Fatalf("fixture lacks a visible storage problem: %d %s", before.Code, before.Body)
			}
			callback := "attention:fail:" + table
			injected := errors.New("injected storage status read failure")
			if err = rig.st.DB().Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
				if tx.Statement.Table == table {
					tx.AddError(injected)
				}
			}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := rig.st.DB().Callback().Query().Remove(callback); err != nil {
					t.Error(err)
				}
			})
			after := rig.do(rig.session, http.MethodGet, "/api/v1/storages?attention=problem", "")
			if after.Code != http.StatusInternalServerError {
				t.Fatalf("failed %s read hidden as successful filtered result: %d %s", table, after.Code, after.Body)
			}
			ordinary := rig.do(rig.session, http.MethodGet, "/api/v1/storages", "")
			if ordinary.Code != http.StatusOK {
				t.Fatalf("ordinary list compatibility changed: %d %s", ordinary.Code, ordinary.Body)
			}
		})
	}
}
