package store

import (
	"errors"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/bus"
)

func TestCreateScheduledInstancesRejectsAStaleGPUGrantForAnyRank(t *testing.T) {
	st := newTestStore(t)
	tenantID := testTenantID(t, st)
	var nodes []*Node
	for _, name := range []string{"grant-leader", "grant-follower"} {
		node, err := st.RegisterNode(name, HashToken(name), name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.GrantTenantResource(tenantID, node.ID, 0, ResourceTypeNode, []string{GrantActionUse}, time.Now().UTC(), nil); err != nil {
			t.Fatal(err)
		}
		if err := st.DB().Create(&GPU{NodeID: node.ID, Ident: "index:0", Index: 0}).Error; err != nil {
			t.Fatal(err)
		}
		nodes = append(nodes, node)
	}
	var follower GPU
	if err := st.DB().Where("node_id = ?", nodes[1].ID).Take(&follower).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := st.GrantTenantResource(tenantID, follower.ID, 0, ResourceTypeGPU, []string{GrantActionUse}, time.Now().UTC(), nil); err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeployment(&Deployment{TenantID: tenantID, NodeID: nodes[0].ID, State: DeployActive})
	if err != nil {
		t.Fatal(err)
	}
	// The planned follower has not reached the database yet. The deployment
	// itself is not blocked by revocation, so the commit must check the card.
	if err := st.RevokeTenantResource(tenantID, follower.ID, ResourceTypeGPU); err != nil {
		t.Fatal(err)
	}
	ranks := []*Instance{
		{UUID: "planned-leader", DeploymentID: dep.ID, NodeID: nodes[0].ID, GPUIndexes: "[0]"},
		{UUID: "planned-follower", DeploymentID: dep.ID, NodeID: nodes[1].ID, GPUIndexes: "[0]"},
	}
	if err := st.CreateScheduledInstances(tenantID, dep.ID, ranks, nil); !errors.Is(err, ErrDeploymentGrantPlacement) {
		t.Fatalf("stale GPU authorization = %v", err)
	}
	if got, err := st.InstancesForDeployment(dep.ID); err != nil || len(got) != 0 {
		t.Fatalf("refused generation left rows = %+v, %v", got, err)
	}
	if _, err := st.GrantTenantResource(tenantID, follower.ID, 0, ResourceTypeGPU, []string{GrantActionUse}, time.Now().UTC(), nil); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateScheduledInstances(tenantID, dep.ID, ranks, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := st.InstancesForDeployment(dep.ID); err != nil || len(got) != 2 {
		t.Fatalf("authorized generation = %+v, %v", got, err)
	}
}

// A replica generation is written whole or not at all: a rank that fails to
// insert takes the ranks before it with it, and nothing is announced. A clean
// write announces every rank after the commit.
func TestCreateInstancesWritesAGenerationWholeOrNotAtAll(t *testing.T) {
	st, err := Open("file:store_create_instances_test?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	node, err := st.RegisterNode("gang-node", HashToken("gang-token"), "gang")
	if err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeployment(&Deployment{TenantID: testTenantID(t, st), ModelID: 1, NodeID: node.ID, State: "active"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateInstance(&Instance{UUID: "taken", DeploymentID: dep.ID, NodeID: node.ID}); err != nil {
		t.Fatal(err)
	}
	sub := st.Bus.Subscribe(16, "instance")
	t.Cleanup(sub.Close)

	file, err := st.UpsertModelFile(&ModelFile{ModelID: 1, NodeID: node.ID, Path: "/opt/aiseed/models/m", State: proto.MFPresent})
	if err != nil {
		t.Fatal(err)
	}
	reads := [][]InstanceModelFile{{{ModelID: 1, ModelFileID: file.ID, HostPath: file.Path}}, {{ModelID: 1, ModelFileID: file.ID, HostPath: file.Path}}}
	err = st.CreateInstances([]*Instance{
		{UUID: "leader", DeploymentID: dep.ID, NodeID: node.ID},
		{UUID: "taken", DeploymentID: dep.ID, NodeID: node.ID},
	}, reads)
	if err == nil {
		t.Fatal("a generation whose follower collides was written")
	}
	var leftover int64
	if err := st.DB().Model(&InstanceModelFile{}).Count(&leftover).Error; err != nil || leftover != 0 {
		t.Fatalf("model file records of the refused generation = %d err=%v, want rolled back", leftover, err)
	}
	if _, err := st.InstanceByUUID("leader"); err != ErrNotFound {
		t.Fatalf("leader of the refused generation = %v, want rolled back", err)
	}
	events, err := st.DeploymentEvents(dep.ID, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev.InstanceUUID == "leader" {
			t.Fatalf("the refused leader left a timeline row: %+v", ev)
		}
	}
	select {
	case ev := <-sub.C():
		t.Fatalf("a refused generation was announced: %+v", ev)
	default:
	}

	if err := st.CreateInstances([]*Instance{
		{UUID: "leader", DeploymentID: dep.ID, NodeID: node.ID},
		{UUID: "follower", DeploymentID: dep.ID, NodeID: node.ID},
	}, reads); err != nil {
		t.Fatal(err)
	}
	for _, uuid := range []string{"leader", "follower"} {
		if inst, err := st.InstanceByUUID(uuid); err != nil || inst.State == "" {
			t.Fatalf("%s = %+v, %v", uuid, inst, err)
		}
		select {
		case ev := <-sub.C():
			if ev.Key != uuid {
				t.Fatalf("announced %q, want %q", ev.Key, uuid)
			}
		default:
			t.Fatalf("%s was not announced", uuid)
		}
	}
	leader, _ := st.InstanceByUUID("leader")
	recorded, err := st.InstanceModelFiles([]uint{leader.ID})
	if err != nil || len(recorded[leader.ID]) != 1 || recorded[leader.ID][0].HostPath != file.Path || recorded[leader.ID][0].ModelFileID != file.ID {
		t.Fatalf("leader reads = %+v err=%v", recorded, err)
	}
	// Deleting the instance takes its records with it.
	if err := st.DeleteInstance("leader"); err != nil {
		t.Fatal(err)
	}
	if recorded, _ = st.InstanceModelFiles([]uint{leader.ID}); len(recorded[leader.ID]) != 0 {
		t.Fatalf("records outlived their instance: %+v", recorded)
	}
}
