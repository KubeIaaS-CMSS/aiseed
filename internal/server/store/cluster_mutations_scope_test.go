package store

import (
	"errors"
	"testing"
	"time"
)

func TestClusterEditsRecheckManageGrantBeforeCommitting(t *testing.T) {
	for _, operation := range []string{"edit", "pools"} {
		t.Run("kube/"+operation, func(t *testing.T) {
			r := newLeaveRig(t)
			tenantID := testTenantID(t, r.st)
			if _, err := r.st.GrantTenantResource(tenantID, r.a.ID, 0, ResourceTypeKubeCluster, []string{GrantActionManage}, time.Time{}, nil); err != nil {
				t.Fatal(err)
			}
			row, err := r.st.KubeClusterByUUIDForTenantAction(r.a.UUID, tenantID, GrantActionManage)
			if err != nil {
				t.Fatal(err)
			}
			row.Name = "changed"
			write := func(id uint) error {
				if operation == "pools" {
					_, _, err := r.st.SetKubeClusterPoolsLeavingForTenant(row.UUID, []KubeClusterPool{{PoolID: "p1", LabelKey: "pool"}}, r.leave, id)
					return err
				}
				_, _, err := r.st.UpdateKubeClusterLeavingForTenant(*row, r.leave, id)
				return err
			}
			if err := write(0); !errors.Is(err, ErrTenantContextRequired) {
				t.Fatalf("missing tenant=%v", err)
			}
			if err := r.st.RevokeTenantResource(tenantID, r.a.ID, ResourceTypeKubeCluster); err != nil {
				t.Fatal(err)
			}
			if err := write(tenantID); !errors.Is(err, ErrNotFound) {
				t.Fatalf("revoked grant edit=%v", err)
			}
			r.nothingHappened(t)
			stored, err := r.st.KubeClusterByUUID(row.UUID)
			if err != nil || stored.Name != r.a.Name || stored.NodeSelector != r.a.NodeSelector {
				t.Fatalf("revoked edit changed cluster: %+v err=%v", stored, err)
			}
			pools, err := r.st.KubeClusterPools(row.ID)
			if err != nil || len(pools[row.ID]) != 0 {
				t.Fatalf("revoked edit changed pools: %+v err=%v", pools, err)
			}
		})
	}
	t.Run("slurm", func(t *testing.T) {
		st := newTestStore(t)
		tenantID := testTenantID(t, st)
		row, err := st.CreateSlurmCluster(SlurmCluster{Name: "original"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.GrantTenantResource(tenantID, row.ID, 0, ResourceTypeSlurmCluster, []string{GrantActionManage}, time.Time{}, nil); err != nil {
			t.Fatal(err)
		}
		loaded, err := st.SlurmClusterByUUIDForTenantAction(row.UUID, tenantID, GrantActionManage)
		if err != nil {
			t.Fatal(err)
		}
		loaded.Name = "changed"
		if _, err := st.UpdateSlurmClusterForTenant(*loaded, 0); !errors.Is(err, ErrTenantContextRequired) {
			t.Fatalf("missing tenant=%v", err)
		}
		if err := st.RevokeTenantResource(tenantID, row.ID, ResourceTypeSlurmCluster); err != nil {
			t.Fatal(err)
		}
		if _, err := st.UpdateSlurmClusterForTenant(*loaded, tenantID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("revoked grant edit=%v", err)
		}
		stored, err := st.SlurmClusterByUUID(row.UUID)
		if err != nil || stored.Name != "original" {
			t.Fatalf("revoked edit changed cluster: %+v err=%v", stored, err)
		}
	})
}
