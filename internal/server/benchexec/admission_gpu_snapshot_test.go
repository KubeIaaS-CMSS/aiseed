package benchexec

import (
	"encoding/json"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestAdmissionSnapshotUsesLaunchCardsWhenInstanceCardsAreEmpty(t *testing.T) {
	for _, empty := range []string{"[]", "null", ""} {
		t.Run(empty, func(t *testing.T) {
			f := newRecheckFixture(t)
			run := f.queued(t, f.node.UUID, EntryInstance, "leader")
			spec, err := json.Marshal(proto.InstanceDesiredState{GPUIndexes: []int{1, 2}})
			if err != nil {
				t.Fatal(err)
			}
			if err := f.st.DB().Model(&store.Instance{}).Where("uuid = ?", "leader").Updates(map[string]any{"GPUIndexes": empty, "DesiredStateJSON": string(spec)}).Error; err != nil {
				t.Fatal(err)
			}
			life := &lifetime{ctx: t.Context(), writes: f.st.BenchmarkExecutionWrites(t.Context()), executions: map[uint]*execution{}}
			f.exec.admit(life)
			got, err := f.st.GetBenchmarkRun(run.ID)
			if err != nil {
				t.Fatal(err)
			}
			var snapshot Snapshot
			if err := json.Unmarshal([]byte(got.TargetSnapshot), &snapshot); err != nil {
				t.Fatal(err)
			}
			if got.State != "pending" || got.NumGPUs != 2 || snapshot.NumGPUs != 2 || len(snapshot.GPUs) != 2 {
				t.Fatalf("admitted state=%s count=%d snapshot=%+v; want both launch cards recorded", got.State, got.NumGPUs, snapshot)
			}
			for i, card := range snapshot.GPUs {
				if card.NodeID != f.node.ID || card.Index != i+1 {
					t.Errorf("card %d=%+v, want node %d index %d", i, card, f.node.ID, i+1)
				}
			}
			var warnings []string
			if err := json.Unmarshal([]byte(got.Warnings), &warnings); err != nil {
				t.Fatal(err)
			}
			if len(warnings) != 1 || warnings[0] != proto.BenchmarkWarningTargetChangedWhileQueued {
				t.Fatalf("warnings=%v, want changed-target warning", warnings)
			}
		})
	}
}
