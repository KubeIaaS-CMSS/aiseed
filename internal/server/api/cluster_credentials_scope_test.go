package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/store"
)

func TestClusterReadGrantDoesNotRevealEnrollmentCredentials(t *testing.T) {
	for _, kind := range []string{store.ResourceTypeKubeCluster, store.ResourceTypeSlurmCluster} {
		t.Run(kind, func(t *testing.T) {
			rig := newTokenRig(t)
			t.Cleanup(func() { _ = rig.st.Close() })
			var id uint
			var token, listPath, secretPath string
			if kind == store.ResourceTypeKubeCluster {
				row, err := rig.st.CreateKubeCluster(store.KubeCluster{Name: "read-cluster", ServerURL: "https://platform.example", Namespace: "aiseed-system"})
				if err != nil {
					t.Fatal(err)
				}
				id, token, listPath, secretPath = row.ID, row.Token, "/api/v1/kube/clusters", "/api/v1/kube/clusters/"+row.UUID+"/manifest"
			} else {
				row, err := rig.st.CreateSlurmCluster(store.SlurmCluster{Name: "read-cluster", ServerURL: "https://platform.example"})
				if err != nil {
					t.Fatal(err)
				}
				id, token, listPath, secretPath = row.ID, row.Token, "/api/v1/slurm/clusters", "/api/v1/slurm/clusters/"+row.UUID+"/setup"
			}
			if _, err := rig.st.GrantTenantResource(1, id, 0, kind, []string{store.GrantActionRead}, time.Time{}, nil); err != nil {
				t.Fatal(err)
			}
			list := rig.do(rig.session, http.MethodGet, listPath, "")
			if list.Code != http.StatusOK || strings.Contains(list.Body.String(), token) {
				t.Errorf("read-only list disclosed enrollment token: status=%d", list.Code)
			}
			secret := rig.do(rig.session, http.MethodGet, secretPath, "")
			if secret.Code != http.StatusNotFound || strings.Contains(secret.Body.String(), token) {
				t.Errorf("read-only credential access=%d", secret.Code)
			}
			if _, err := rig.st.GrantTenantResource(1, id, 0, kind, []string{store.GrantActionManage}, time.Time{}, nil); err != nil {
				t.Fatal(err)
			}
			list = rig.do(rig.session, http.MethodGet, listPath, "")
			if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), token) {
				t.Errorf("manager did not receive enrollment command: status=%d", list.Code)
			}
			secret = rig.do(rig.session, http.MethodGet, secretPath, "")
			if secret.Code != http.StatusOK || !strings.Contains(secret.Body.String(), token) {
				t.Errorf("manager credential access=%d", secret.Code)
			}
			if err := rig.st.RevokeTenantResource(1, id, kind); err != nil {
				t.Fatal(err)
			}
			secret = rig.do(rig.session, http.MethodGet, secretPath, "")
			if secret.Code != http.StatusNotFound || strings.Contains(secret.Body.String(), token) {
				t.Errorf("revoked credential access=%d", secret.Code)
			}
		})
	}
}
