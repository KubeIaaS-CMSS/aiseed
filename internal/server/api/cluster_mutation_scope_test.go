package api

import (
	"net/http"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/store"
)

func TestClusterMutationRequiresManageGrantBeforeWriting(t *testing.T) {
	for _, kind := range []string{store.ResourceTypeKubeCluster, store.ResourceTypeSlurmCluster} {
		for _, action := range []string{"none", store.GrantActionRead, store.GrantActionUse} {
			for _, operation := range []string{"revoke", "delete", "edit", "apply", "remove", "pools"} {
				if kind == store.ResourceTypeSlurmCluster && operation == "pools" {
					continue
				}
				t.Run(kind+"/"+action+"/"+operation, func(t *testing.T) {
					rig := newTokenRig(t)
					t.Cleanup(func() { _ = rig.st.Close() })
					var id uint
					var uuid, path string
					if kind == store.ResourceTypeKubeCluster {
						row, err := rig.st.CreateKubeCluster(store.KubeCluster{Name: "private-cluster", ServerURL: "https://platform.example"})
						if err != nil {
							t.Fatal(err)
						}
						id, uuid, path = row.ID, row.UUID, "/api/v1/kube/clusters/"+row.UUID
					} else {
						row, err := rig.st.CreateSlurmCluster(store.SlurmCluster{Name: "private-cluster", ServerURL: "https://platform.example"})
						if err != nil {
							t.Fatal(err)
						}
						id, uuid, path = row.ID, row.UUID, "/api/v1/slurm/clusters/"+row.UUID
					}
					if action != "none" {
						if _, err := rig.st.GrantTenantResource(1, id, 0, kind, []string{action}, time.Time{}, nil); err != nil {
							t.Fatal(err)
						}
					}
					method, body := http.MethodDelete, ""
					switch operation {
					case "revoke":
						method, path = http.MethodPost, path+"/revoke"
					case "edit":
						method, body = http.MethodPut, `{"name":"unauthorized-change"}`
					case "apply", "remove":
						method, path, body = http.MethodPost, path+"/"+operation, `{"dry_run":false}`
					case "pools":
						method, path, body = http.MethodPut, path+"/pools", `{"provider_pool_ids":["unauthorized-pool"]}`
					}
					if kind == store.ResourceTypeSlurmCluster && operation == "remove" {
						body = `{"dry_run":false,"step":"remove_check"}`
					}
					res := rig.do(rig.session, method, path, body)
					if res.Code != http.StatusNotFound {
						t.Errorf("unauthorized mutation=%d %s", res.Code, res.Body)
					}
					if kind == store.ResourceTypeKubeCluster {
						row, err := rig.st.KubeClusterByUUID(uuid)
						if err != nil || row.RevokedAt != nil || row.Name != "private-cluster" {
							t.Errorf("unauthorized kube write persisted: err=%v", err)
						}
					} else {
						row, err := rig.st.SlurmClusterByUUID(uuid)
						if err != nil || row.RevokedAt != nil || row.Name != "private-cluster" {
							t.Errorf("unauthorized Slurm write persisted: err=%v", err)
						}
					}
				})
			}
		}
	}
}
