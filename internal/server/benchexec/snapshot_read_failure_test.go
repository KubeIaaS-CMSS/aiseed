package benchexec

import (
	"errors"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/store"
)

type failingSnapshotStore struct {
	*store.Store
	modelError error
	nodeError  error
	nodeID     uint
}

func (s *failingSnapshotStore) GetModel(id uint) (*store.Model, error) {
	if s.modelError != nil {
		return nil, s.modelError
	}
	return s.Store.GetModel(id)
}
func (s *failingSnapshotStore) NodeByID(id uint) (*store.Node, error) {
	if s.nodeError != nil && id == s.nodeID {
		return nil, s.nodeError
	}
	return s.Store.NodeByID(id)
}

func TestAdmissionRetriesTransientSnapshotFactFailures(t *testing.T) {
	for _, fact := range []string{"model", "leader node", "replica node"} {
		t.Run(fact, func(t *testing.T) {
			f := newRecheckFixture(t)
			broken := &failingSnapshotStore{Store: f.st}
			want := errors.New("fixture fact read unavailable")
			switch fact {
			case "model":
				broken.modelError = want
			case "leader node":
				broken.nodeID, broken.nodeError = f.node.ID, want
			case "replica node":
				node, err := f.st.RegisterNode("replica-node", store.HashToken("replica"), "replica")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.st.CreateInstance(&store.Instance{UUID: "replica", DeploymentID: f.dep.ID, NodeID: node.ID, State: proto.InstRunning, APIPort: 31001, GPUIndexes: `[0]`}); err != nil {
					t.Fatal(err)
				}
				broken.nodeID, broken.nodeError = f.node.ID, want
			}
			origin, entry := f.node.UUID, EntryInstance
			if fact == "replica node" {
				origin, entry = "server", EntryGateway
			}
			run := f.queued(t, origin, entry, "leader")
			f.exec.d.Store = broken
			if _, _, err := f.exec.recheck(run); !errors.Is(err, want) {
				t.Fatalf("recheck error = %v, want preserved read error", err)
			}
			life := &lifetime{ctx: t.Context(), writes: f.st.BenchmarkExecutionWrites(t.Context()), executions: map[uint]*execution{}}
			f.exec.admit(life)
			got, err := f.st.GetBenchmarkRun(run.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.State != "queued" || got.AdmittedAt != nil || got.TargetSnapshot != run.TargetSnapshot || got.Warnings != "" {
				t.Fatalf("temporary read changed queued run: %+v", got)
			}
			f.exec.d.Store = f.st
			f.exec.admit(life)
			got, err = f.st.GetBenchmarkRun(run.ID)
			if err != nil || got.State != "pending" || got.AdmittedAt == nil || got.TargetSnapshot != run.TargetSnapshot || got.Warnings != "" {
				t.Fatalf("recovered read did not admit cleanly: %+v err=%v", got, err)
			}
		})
	}
}
