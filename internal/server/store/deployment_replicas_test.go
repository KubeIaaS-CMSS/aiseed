package store

import (
	"errors"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/bus"
)

func TestScaleDeploymentReplicasDrainsTheNamedInstancesAtomically(t *testing.T) {
	st, err := Open("file:store_scale_replicas_test?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	node, err := st.RegisterNode("scale-node", HashToken("scale-token"), "scale")
	if err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeployment(&Deployment{TenantID: testTenantID(t, st), ModelID: 1, NodeID: node.ID, State: "active", Replicas: 3})
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateDeployment(&Deployment{TenantID: testTenantID(t, st), ModelID: 1, NodeID: node.ID, State: "active", Replicas: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []Instance{
		{UUID: "keep", DeploymentID: dep.ID},
		{UUID: "drop", DeploymentID: dep.ID},
		{UUID: "elsewhere", DeploymentID: other.ID},
	} {
		row.NodeID, row.State = node.ID, proto.InstRunning
		if _, err := st.CreateInstance(&row); err != nil {
			t.Fatal(err)
		}
	}
	sub := st.Bus.Subscribe(64, "instance", "deployment")
	defer sub.Close()

	// An instance of another deployment writes nothing, not even the count.
	if err := st.ScaleDeploymentReplicas(dep.ID, 3, 2, []string{"drop", "elsewhere"}); !errors.Is(err, ErrStateChanged) {
		t.Fatalf("foreign instance: err = %v", err)
	}
	// A count read before another scale landed writes nothing either.
	if err := st.ScaleDeploymentReplicas(dep.ID, 4, 2, []string{"drop"}); !errors.Is(err, ErrStateChanged) {
		t.Fatalf("stale count: err = %v", err)
	}
	if got, _ := st.GetDeployment(dep.ID); got.Replicas != 3 {
		t.Fatalf("replicas after a refused scale = %d", got.Replicas)
	}
	if got, _ := st.InstanceByUUID("drop"); got.State != proto.InstRunning {
		t.Fatalf("drop after a refused scale = %s", got.State)
	}

	if err := st.ScaleDeploymentReplicas(dep.ID, 3, 2, []string{"drop"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetDeployment(dep.ID); got.Replicas != 2 {
		t.Fatalf("replicas = %d", got.Replicas)
	}
	if got, _ := st.InstanceByUUID("drop"); got.State != proto.InstDraining || got.Message != replicaRemovedMessage {
		t.Fatalf("drop = %s %q", got.State, got.Message)
	}
	if got, _ := st.InstanceByUUID("keep"); got.State != proto.InstRunning {
		t.Fatalf("keep = %s", got.State)
	}
	seen := map[string]bool{}
	deadline := time.After(5 * time.Second)
	for !seen["instance/drop"] || !seen["deployment/"+uintKey(dep.ID)] {
		select {
		case ev := <-sub.C():
			seen[ev.Topic+"/"+ev.Key] = true
		case <-deadline:
			t.Fatalf("published = %v", seen)
		}
	}
	// The instance the controller failed meanwhile is not drained back
	// into the timeline of a live replica.
	if err := st.SetInstanceFailed("keep", proto.RuntimeFailure{Code: proto.ErrorContainerExited}, "engine exited"); err != nil {
		t.Fatal(err)
	}
	if err := st.ScaleDeploymentReplicas(dep.ID, 2, 1, []string{"keep"}); !errors.Is(err, ErrStateChanged) {
		t.Fatalf("draining a failed instance: err = %v", err)
	}
	if got, _ := st.InstanceByUUID("keep"); got.State != proto.InstFailed {
		t.Fatalf("keep = %s, want failed kept", got.State)
	}
	if err := st.ScaleDeploymentReplicas(9999, 1, 1, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown deployment: err = %v", err)
	}
}

func TestSetDeploymentReplicaUnitsWritesTheListAndCount(t *testing.T) {
	st, err := Open("file:store_replica_units_test?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	dep, err := st.CreateDeployment(&Deployment{TenantID: testTenantID(t, st), ModelID: 1, NodeID: 1, NodeIDs: "[1,2]", NNodes: 2, State: "active", Replicas: 1, MasterAddr: "10.0.0.1", Placement: `{"tp":4,"pp":1}`})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetDeploymentReplicaUnits(dep.ID, ReplicaUnitsPatch{Placement: `{"tp":4,"units":[{"node_uuid":"n1"}]}`, NodeIDs: "[1,2,3,4]", NodeID: 1, Replicas: 2}); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetDeployment(dep.ID)
	if got.Replicas != 2 || got.NodeIDs != "[1,2,3,4]" || got.NodeID != 1 || got.Placement != `{"tp":4,"units":[{"node_uuid":"n1"}]}` {
		t.Fatalf("deployment = %+v", got)
	}
	if got.MasterAddr != "10.0.0.1" {
		t.Fatalf("master address = %q with the first leader unchanged, want it kept", got.MasterAddr)
	}
	// The first replica is now led from node 3: the address stored for node 1
	// is no rendezvous for it.
	if err := st.SetDeploymentReplicaUnits(dep.ID, ReplicaUnitsPatch{Placement: `{"tp":4,"units":[{"node_uuid":"n3"}]}`, NodeIDs: "[3,4]", NodeID: 3, Replicas: 1}); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetDeployment(dep.ID); got.NodeID != 3 || got.MasterAddr != "" {
		t.Fatalf("after the first leader moved: node %d master %q, want 3 and cleared", got.NodeID, got.MasterAddr)
	}
	if err := st.SetDeploymentReplicaUnits(9999, ReplicaUnitsPatch{Placement: "{}", NodeIDs: "[]", NodeID: 1, Replicas: 1}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown deployment: err = %v", err)
	}
}

func TestScaleDeploymentReplicasAdjustsTenantQuotaAtomically(t *testing.T) {
	st := newTestStore(t)
	tenantID := testTenantID(t, st)
	if err := st.SetTenantQuota(tenantID, QuotaInstances, 2, 1); err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeployment(&Deployment{TenantID: tenantID, Name: "quota-scale", Replicas: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ScaleDeploymentReplicas(dep.ID, 1, 2, nil); err != nil {
		t.Fatal(err)
	}
	_, usage, err := st.TenantQuota(tenantID, QuotaInstances)
	if err != nil || usage.Running != 2 {
		t.Fatalf("scaled usage=%+v err=%v", usage, err)
	}
	if err := st.ScaleDeploymentReplicas(dep.ID, 2, 3, nil); err == nil {
		t.Fatal("scale crossed the tenant instance quota")
	} else {
		var exceeded *QuotaExceededError
		if !errors.As(err, &exceeded) || exceeded.Dimension != QuotaInstances {
			t.Fatalf("quota error=%v", err)
		}
	}
	got, err := st.GetDeployment(dep.ID)
	if err != nil || got.Replicas != 2 {
		t.Fatalf("failed scale changed replicas=%d err=%v", got.Replicas, err)
	}
}

func TestSetDeploymentReplicaUnitsAdjustsMultiNodeQuotaAtomically(t *testing.T) {
	st := newTestStore(t)
	tenantID := testTenantID(t, st)
	if err := st.SetTenantQuota(tenantID, QuotaGPUCards, 2, 1); err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeployment(&Deployment{TenantID: tenantID, Name: "quota-units", NodeIDs: "[1,2]", NNodes: 2, Replicas: 1})
	if err != nil {
		t.Fatal(err)
	}
	patch := ReplicaUnitsPatch{Placement: `{"tp":1}`, NodeIDs: "[1,2,3,4,5,6]", NodeID: 1, Replicas: 2}
	if err := st.SetDeploymentReplicaUnits(dep.ID, patch); err == nil {
		t.Fatal("multi-node update crossed the tenant GPU quota")
	} else {
		var exceeded *QuotaExceededError
		if !errors.As(err, &exceeded) || exceeded.Dimension != QuotaGPUCards {
			t.Fatalf("quota error=%v", err)
		}
	}
	got, err := st.GetDeployment(dep.ID)
	if err != nil || got.Replicas != 1 || got.NodeIDs != "[1,2]" {
		t.Fatalf("failed units update changed deployment=%+v err=%v", got, err)
	}
}

func TestQuotaScaleDownRetainsDrainingReplicaUntilDeletion(t *testing.T) {
	for _, multi := range []bool{false, true} {
		name := "single"
		if multi {
			name = "multi"
		}
		t.Run(name, func(t *testing.T) {
			st := newTestStore(t)
			tenant := testTenantID(t, st)
			nodes := 1
			if multi {
				nodes = 2
			}
			dep, err := st.CreateDeployment(&Deployment{TenantID: tenant, Name: "draining", Replicas: 2, NNodes: nodes, CPULimitMillis: 500})
			if err != nil {
				t.Fatal(err)
			}
			for _, group := range []string{"keep", "drop"} {
				for rank := range nodes {
					inst := &Instance{UUID: group + uintKey(uint(rank)), DeploymentID: dep.ID, NodeID: uint(rank + 1), State: proto.InstRunning}
					if multi {
						inst.DistGroup = group
						inst.NodeRank = rank
						inst.NNodes = nodes
					}
					if _, err := st.CreateInstance(inst); err != nil {
						t.Fatal(err)
					}
				}
			}
			if multi {
				err = st.SetDeploymentReplicaUnits(dep.ID, ReplicaUnitsPatch{NodeIDs: "[1,2]", NodeID: 1, Replicas: 1})
			} else {
				err = st.ScaleDeploymentReplicas(dep.ID, 2, 1, []string{"drop0"})
			}
			if err != nil {
				t.Fatal(err)
			}
			check := func(want int64) {
				t.Helper()
				for dim, count := range map[string]int64{QuotaInstances: want, QuotaCPUMilliCores: 500 * want, QuotaGPUCards: want * int64(nodes)} {
					_, u, err := st.TenantQuota(tenant, dim)
					if err != nil || u.Running+u.Reserved != count {
						t.Errorf("%s=%+v want=%d err=%v", dim, u, count, err)
					}
				}
			}
			check(2)
			for rank := range nodes {
				if err := st.DeleteInstance("drop" + uintKey(uint(rank))); err != nil {
					t.Fatal(err)
				}
				if rank+1 < nodes {
					check(2)
				}
			}
			check(1)
		})
	}
}
