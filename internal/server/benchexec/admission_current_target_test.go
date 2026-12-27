package benchexec

import (
	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/store"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
)

func TestGatewayAdmissionRefreshesRetainedLeaderAndCurrentGPUCount(t *testing.T) {
	for _, retired := range []string{"stopped", "asleep"} {
		t.Run(retired, func(t *testing.T) {
			f := newRecheckFixture(t)
			run := f.queued(t, "server", EntryGateway, "leader")
			updates := map[string]any{"state": "stopped"}
			if retired == "asleep" {
				updates = map[string]any{"sleep_level": 1}
			}
			if err := f.st.DB().Model(&store.Instance{}).Where("uuid = ?", "leader").Updates(updates).Error; err != nil {
				t.Fatal(err)
			}
			node, err := f.st.RegisterNode("new-node", store.HashToken("new-node"), "new-node")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.st.CreateInstance(&store.Instance{UUID: "replacement", DeploymentID: f.dep.ID, NodeID: node.ID, State: proto.InstRunning, APIPort: 31001, GPUIndexes: `[0,1]`, Image: "engine:2"}); err != nil {
				t.Fatal(err)
			}
			// A sleeping worker is excluded from both the refreshed card list and its count.
			if _, err := f.st.CreateInstance(&store.Instance{UUID: "sleeping", DeploymentID: f.dep.ID, NodeID: node.ID, State: proto.InstRunning, SleepLevel: 1, APIPort: 31002, GPUIndexes: `[2,3]`}); err != nil {
				t.Fatal(err)
			}
			admission, gone, err := f.exec.recheck(run)
			var snapshot Snapshot
			if err != nil || gone != nil {
				t.Fatalf("recheck=%+v gone=%+v err=%v", admission, gone, err)
			}
			if err := json.Unmarshal([]byte(admission.TargetSnapshot), &snapshot); err != nil {
				t.Fatal(err)
			}
			if admission.InstanceUUID != "replacement" || admission.NumGPUs == nil || *admission.NumGPUs != 2 || snapshot.InstanceUUID != "replacement" || snapshot.NodeID != node.ID || snapshot.Image != "engine:2" || snapshot.NumGPUs != 2 || len(snapshot.GPUs) != 2 {
				t.Fatalf("admission=%+v snapshot=%+v", admission, snapshot)
			}
			if len(admission.Warnings) != 1 || admission.Warnings[0] != proto.BenchmarkWarningTargetChangedWhileQueued {
				t.Fatalf("change warnings=%v", admission.Warnings)
			}
			open, err := f.st.ActiveBenchmarkRuns()
			if err != nil || len(open) != 1 || open[0].TargetNodeID != node.ID {
				t.Fatalf("occupancy=%+v err=%v", open, err)
			}
			other, err := f.st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "other", State: "active"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.st.CreateInstance(&store.Instance{UUID: "other-target", DeploymentID: other.ID, NodeID: node.ID, State: proto.InstRunning, APIPort: 31003, GPUIndexes: `[4]`}); err != nil {
				t.Fatal(err)
			}
			_, err = f.st.CreateBenchmarkRun(&store.BenchmarkRun{Name: "contender", TargetKind: "instance", DeploymentID: other.ID, InstanceUUID: "other-target", LoadOrigin: "different-origin"}, store.BenchmarkConflictRefuse)
			var conflict *store.BenchmarkConflictError
			if !errors.As(err, &conflict) || len(conflict.Standing.Blockers) == 0 || conflict.Standing.Blockers[0].Kind != "target_node" {
				t.Fatalf("replacement node not reserved: %v", err)
			}
			life := &lifetime{ctx: t.Context(), writes: f.st.BenchmarkExecutionWrites(t.Context()), executions: map[uint]*execution{}}
			f.exec.admit(life)
			got, err := f.st.GetBenchmarkRun(run.ID)
			if err != nil || got.State != "pending" || got.InstanceUUID != "replacement" || got.NumGPUs != 2 {
				t.Fatalf("persisted=%+v err=%v", got, err)
			}
		})
	}
}

func TestDirectSnapshotCountsOnlyMeasuredInstanceAfterScale(t *testing.T) {
	f := newRecheckFixture(t)
	run := f.queued(t, f.node.UUID, EntryInstance, "leader")
	if _, err := f.st.CreateInstance(&store.Instance{UUID: "other-replica", DeploymentID: f.dep.ID, NodeID: f.node.ID, State: proto.InstRunning, APIPort: 31001, GPUIndexes: `[1,2]`}); err != nil {
		t.Fatal(err)
	}
	admission, _, err := f.exec.recheck(run)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot Snapshot
	if err := json.Unmarshal([]byte(admission.TargetSnapshot), &snapshot); err != nil {
		t.Fatal(err)
	}
	if admission.NumGPUs == nil || *admission.NumGPUs != 1 || snapshot.NumGPUs != 1 || len(snapshot.GPUs) != 1 {
		t.Fatalf("admission=%+v snapshot=%+v", admission, snapshot)
	}
}

func TestRecheckNeverReadsAnotherTenantsDeployment(t *testing.T) {
	f := newRecheckFixture(t)
	foreignTenant := store.Tenant{Slug: "benchexec-foreign", Name: "Foreign", Status: store.TenantStatusActive}
	if err := f.st.DB().Create(&foreignTenant).Error; err != nil {
		t.Fatal(err)
	}
	foreign, err := f.st.CreateDeployment(&store.Deployment{TenantID: foreignTenant.ID, Name: "foreign", ServedName: "foreign-served", State: "active"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.CreateInstance(&store.Instance{UUID: "foreign-leader", DeploymentID: foreign.ID, NodeID: f.node.ID, State: proto.InstRunning, APIPort: 31001, GPUIndexes: `[0]`}); err != nil {
		t.Fatal(err)
	}
	run := f.queued(t, f.node.UUID, EntryInstance, "leader")
	run.DeploymentID = foreign.ID
	run.InstanceUUID = "foreign-leader"
	_, gone, err := f.exec.recheck(run)
	if err != nil {
		t.Fatal(err)
	}
	if gone == nil || gone.What != "deployment" || gone.ID != fmt.Sprint(foreign.ID) {
		t.Fatalf("gone=%+v, want foreign deployment to be hidden", gone)
	}
}
