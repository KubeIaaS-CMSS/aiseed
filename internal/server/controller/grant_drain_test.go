package controller

import (
	"context"
	"errors"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestGPUGrantRevocationDrainsOnlyTheAffectedGeneration(t *testing.T) {
	st, hub, nodes, model := poolFixture(t, "gpu-grant-drain", 2, 2)
	node, err := st.NodeByID(nodes[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	cards := node.OwnedGPUs()
	if len(cards) != 2 {
		t.Fatalf("want two fixture cards, got %v", cards)
	}
	now := time.Now().UTC()
	for _, card := range cards {
		if _, err := st.GrantTenantResource(1, card.ID, 1, store.ResourceTypeGPU, []string{store.GrantActionUse}, now, nil); err != nil {
			t.Fatal(err)
		}
	}
	dep := poolDeployment(t, st, model, node.ID, 3, store.PlacementSpread, nil)
	otherTenant, err := st.CreateTenant("other-drain-tenant", "Other", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	otherDep, err := st.CreateDeployment(&store.Deployment{TenantID: otherTenant.ID, NodeID: node.ID, Name: "other", State: store.DeployActive})
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []*store.Instance{
		{UUID: "revoked-rank", DeploymentID: dep.ID, NodeID: node.ID, GPUIdents: `["` + cards[0].Ident + `"]`, DistGroup: "group", DistAttempt: 1},
		{UUID: "remote-rank", DeploymentID: dep.ID, NodeID: nodes[1].ID, DistGroup: "group", DistAttempt: 1},
		{UUID: "healthy-rank", DeploymentID: dep.ID, NodeID: node.ID, GPUIdents: `["` + cards[1].Ident + `"]`, DistGroup: "group", DistAttempt: 2},
		{UUID: "other-tenant", DeploymentID: otherDep.ID, NodeID: node.ID, GPUIdents: `["` + cards[0].Ident + `"]`},
	} {
		in.State = proto.InstRunning
		if _, err := st.CreateInstance(in); err != nil {
			t.Fatal(err)
		}
	}
	wantState := func(uuid, state string, marked bool) {
		t.Helper()
		got, err := st.InstanceByUUID(uuid)
		if err != nil || got.State != state || (got.GrantDrainStartedAt != nil) != marked {
			t.Fatalf("%s: got %+v, error %v; want %s, grant drain=%v", uuid, got, err, state, marked)
		}
	}
	if err := st.RevokeTenantResource(1, cards[0].ID, store.ResourceTypeGPU); err != nil {
		t.Fatal(err)
	}
	wantState("revoked-rank", proto.InstDraining, true)
	wantState("remote-rank", proto.InstDraining, true)
	wantState("healthy-rank", proto.InstRunning, false)
	wantState("other-tenant", proto.InstRunning, false)
	if _, err := st.CreateInstance(&store.Instance{UUID: "stale-launch", DeploymentID: dep.ID, NodeID: node.ID}); !errors.Is(err, store.ErrDeploymentExpansionBlocked) {
		t.Fatalf("launch after revocation error = %v", err)
	}
	ctx := context.Background()
	// A fresh controller must find the committed drain and respect requests
	// still running on either rank, even after the regular drain deadline.
	ctrl := New(st, hub, nil)
	ctrl.now = func() time.Time { return now.Add(drainMax + time.Second) }
	ctrl.SetDrainProbe(fakeDrainProbe{"remote-rank": 1})
	if err := ctrl.reconcileDeployment(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	wantState("revoked-rank", proto.InstDraining, true)
	wantState("remote-rank", proto.InstDraining, true)
	if len(hub.updates) != 0 {
		t.Fatalf("still busy, got agent updates: %+v", hub.updates)
	}
	ctrl.SetDrainProbe(fakeDrainProbe{})
	hub.online[nodes[1].UUID] = false
	if err := ctrl.reconcileDeployment(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	wantState("revoked-rank", proto.InstRemoving, true)
	wantState("remote-rank", proto.InstRemoving, true)
	if len(hub.updates[node.UUID]) != 1 || len(hub.updates[nodes[1].UUID]) != 0 {
		t.Fatalf("cleanup pushes with one rank offline: %+v", hub.updates)
	}
	for _, uuid := range []string{"revoked-rank", "remote-rank"} {
		if err := st.UpdateInstanceStatus(proto.InstanceStatus{UUID: uuid, State: proto.InstStopped}); err != nil {
			t.Fatal(err)
		}
		if err := ctrl.reconcileDeployment(ctx, dep.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := st.InstanceByUUID(uuid); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("confirmed teardown of %s: %v", uuid, err)
		}
	}
	wantState("healthy-rank", proto.InstRunning, false)
	wantState("other-tenant", proto.InstRunning, false)
}

func TestRevokedGrantPreventsDispatchOfExistingPendingInstance(t *testing.T) {
	st, hub, nodes, model := poolFixture(t, "grant-drain-pending", 1, 1)
	dep := poolDeployment(t, st, model, nodes[0].ID, 1, store.PlacementSpread, nil)
	in, err := st.CreateInstance(&store.Instance{UUID: "pending-launch", DeploymentID: dep.ID, NodeID: nodes[0].ID,
		DesiredStateJSON: `{"uuid":"pending-launch","desired_state":"running"}`})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RevokeTenantResource(dep.TenantID, nodes[0].ID, store.ResourceTypeNode); err != nil {
		t.Fatal(err)
	}
	ctrl := New(st, hub, nil)
	if err := ctrl.startScheduledInstance(dep, nodes[0], in); err != nil {
		t.Fatal(err)
	}
	if len(hub.updates) != 0 {
		t.Fatalf("a stale launch was dispatched: %+v", hub.updates)
	}
	desired, err := st.DesiredStateForNode(nodes[0].ID)
	if err != nil || len(desired.Instances) != 1 || desired.Instances[0].UUID != in.UUID || desired.Instances[0].DesiredState != "stopped" {
		t.Fatalf("reconnect desired state = %+v, err=%v; want cleanup only", desired.Instances, err)
	}
}
