package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"aiseed.ai/aiseed/internal/server/store"
)

func TestPlatformResourceCreationDoesNotGrantActiveTenantAccess(t *testing.T) {
	for _, tc := range []struct{ kind, path, body string }{
		{store.ResourceTypeStorage, "/api/v1/storages", `{"name":"unassigned-storage","type":"local","path":"/srv/unassigned","all_nodes":true,"enabled":true}`},
		{store.ResourceTypeKubeCluster, "/api/v1/kube/clusters", kubeCreateBody},
		{store.ResourceTypeSlurmCluster, "/api/v1/slurm/clusters", slurmCreateBody},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			rig := newTokenRig(t)
			t.Cleanup(func() { _ = rig.st.Close() })
			res := rig.do(rig.session, http.MethodPost, tc.path, tc.body)
			if res.Code != http.StatusCreated {
				t.Fatalf("create=%d %s", res.Code, res.Body)
			}
			var created struct {
				ID uint `json:"id"`
			}
			if err := json.Unmarshal(res.Body.Bytes(), &created); err != nil || created.ID == 0 {
				t.Fatalf("created=%s err=%v", res.Body, err)
			}
			var count int64
			if err := rig.st.DB().Model(&store.TenantResourceGrant{}).Where("resource_type = ? AND resource_id = ?", tc.kind, created.ID).Count(&count).Error; err != nil || count != 0 {
				t.Errorf("creation implicitly granted resource: count=%d err=%v", count, err)
			}
			list := rig.do(rig.session, http.MethodGet, tc.path, "")
			var envelope struct {
				Items []struct {
					ID uint `json:"id"`
				} `json:"items"`
			}
			if err := json.Unmarshal(list.Body.Bytes(), &envelope); err != nil || list.Code != http.StatusOK {
				t.Fatalf("tenant list=%d %s err=%v", list.Code, list.Body, err)
			}
			for _, row := range envelope.Items {
				if row.ID == created.ID {
					t.Errorf("unassigned resource appeared in tenant list")
				}
			}
		})
	}
}

func TestKubeCreationRejectsAnUnassignedPlatformNameCollision(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	if _, err := rig.st.CreateKubeCluster(store.KubeCluster{Name: "prod", ServerURL: "https://platform.example"}); err != nil {
		t.Fatal(err)
	}
	res := rig.do(rig.session, http.MethodPost, "/api/v1/kube/clusters", kubeCreateBody)
	if res.Code != http.StatusConflict {
		t.Fatalf("duplicate platform name=%d %s", res.Code, res.Body)
	}
	rows, err := rig.st.KubeClusters()
	if err != nil || len(rows) != 1 {
		t.Fatalf("duplicate persisted: rows=%d err=%v", len(rows), err)
	}
}
