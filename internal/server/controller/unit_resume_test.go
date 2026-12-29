package controller

import (
	"testing"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/deployment"
	"aiseed.ai/aiseed/internal/server/planning"
	"aiseed.ai/aiseed/internal/server/store"
)

func resumeAfterNodeGrantRevocation(t *testing.T, st *store.Store, dep *store.Deployment, node *store.Node) {
	t.Helper()
	const uuid = "previously-running-revoked-rank"
	if dep.NNodes > 1 {
		// A follower in a historical topology is affected when its
		// deployment actually has a generation running there.
		if _, err := st.CreateInstance(&store.Instance{UUID: uuid, DeploymentID: dep.ID, NodeID: node.ID,
			State: proto.InstRunning, GPUIndexes: "[0]", DistGroup: "retired-generation"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.RevokeTenantResource(dep.TenantID, node.ID, store.ResourceTypeNode); err != nil {
		t.Fatal(err)
	}
	if dep.NNodes > 1 {
		if err := st.TransitionInstances(dep.ID, []string{uuid}, []string{proto.InstDraining}, proto.InstStopped, "agent confirmed cleanup"); err != nil {
			t.Fatal(err)
		}
		if err := st.DeleteInstance(uuid); err != nil {
			t.Fatal(err)
		}
	}
	svc := deployment.New(deployment.Deps{Store: st})
	if err := svc.ResumeScheduling(t.Context(), dep.TenantID, dep.ID, store.AuditEvent{
		ActorTenantID: dep.TenantID, ActorUserID: 1, PrincipalKind: "platform_capability",
		Reason: "resume on the authorized spare", CorrelationID: "controller-grant-resume",
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAutomaticReplicaResumesOnAuthorizedSpare(t *testing.T) {
	f := newFailoverFixture(t, "resume-multi", 3)
	dep := f.multiNode(t, "resume-multi")
	f.auto(t, dep)
	resumeAfterNodeGrantRevocation(t, f.st, dep, f.nodes[1])
	f.settle(t, dep.ID, 3)
	got := failoverUnits(t, f.st, dep.ID)
	if len(got) != 1 || len(got[0]) != 2 || got[0][0] != f.nodes[0].UUID || got[0][1] != f.nodes[2].UUID {
		t.Fatalf("units = %v; want the original leader and the authorized spare", got)
	}
	assertNoLaunchOnRevokedNode(t, f.st, dep.ID, f.nodes[1].ID, 2)
}

func TestAutomaticPDResumesOnAuthorizedSpare(t *testing.T) {
	f := newPDFixture(t, "resume-pd", twoPrefillOneDecode)
	spare := addPDSpare(t, f, "resume-pd-n3")
	if err := f.st.SetDeploymentUnitsAuto(f.dep.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	resumeAfterNodeGrantRevocation(t, f.st, f.dep, f.nodes["n2"])
	for range 4 {
		f.reconcile(t)
	}
	dep, err := f.st.GetDeployment(f.dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	pd, err := planning.PDOf(dep.Placement)
	if err != nil || pd == nil {
		t.Fatalf("placement = %s: %v", dep.Placement, err)
	}
	if decode := pd.Units("decode"); len(decode) != 1 || decode[0].NodeUUID != spare.UUID {
		t.Fatalf("decode = %+v; want authorized spare %s", decode, spare.UUID)
	}
	assertNoLaunchOnRevokedNode(t, f.st, f.dep.ID, f.nodes["n2"].ID, 3)
}

func assertNoLaunchOnRevokedNode(t *testing.T, st *store.Store, depID, revoked uint, wantCount int) {
	t.Helper()
	insts, err := st.InstancesForDeployment(depID)
	if err != nil || len(insts) != wantCount {
		t.Fatalf("instances = %+v, err = %v; want %d", insts, err, wantCount)
	}
	for _, in := range insts {
		if in.NodeID == revoked {
			t.Fatalf("placed instance %s on revoked node", in.UUID)
		}
	}
}
