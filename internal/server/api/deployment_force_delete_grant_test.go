package api

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestForceDeleteCleansRevokedNodesWithoutTouchingAnotherTenant(t *testing.T) {
	var st *store.Store
	var notified []string
	var own []string
	t.Cleanup(func() {
		if st != nil {
			_ = st.Close()
		}
	})
	rig := newTokenRig(t, func(d *Deps) {
		st = d.Store
		d.NodeSync = nodeSyncCallbacks{full: func(uuid string) error {
			notified = append(notified, uuid)
			for _, victim := range own {
				if _, err := st.InstanceByUUID(victim); !errors.Is(err, store.ErrNotFound) {
					t.Fatalf("sync before the deletion committed for %s: %v", victim, err)
				}
			}
			node, err := st.NodeByUUID(uuid)
			if err != nil {
				t.Fatal(err)
			}
			desired, err := st.DesiredStateForNode(node.ID)
			if err != nil {
				t.Fatal(err)
			}
			if uuid == "fd-shared" {
				if len(desired.Instances) != 1 || desired.Instances[0].UUID != "fd-other" || desired.Instances[0].DesiredState != "running" {
					t.Fatalf("shared node desired state = %+v; want only the other tenant's instance", desired.Instances)
				}
			} else if len(desired.Instances) != 0 {
				t.Fatalf("unreachable node desired state still needs instances: %+v", desired.Instances)
			}
			if uuid == "fd-offline" {
				return errors.New("node disconnected")
			}
			return nil
		}}
	})
	node := func(uuid string) *store.Node {
		t.Helper()
		n, err := st.RegisterNode(uuid, store.HashToken(uuid), uuid)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	shared, offline, unrelated := node("fd-shared"), node("fd-offline"), node("fd-unrelated")
	other, err := st.CreateTenant("force-delete-other", "Other", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	deployment := func(tenantID, nodeID uint, name string) *store.Deployment {
		t.Helper()
		dep, err := st.CreateDeployment(&store.Deployment{TenantID: tenantID, NodeID: nodeID, Name: name, State: store.DeployActive})
		if err != nil {
			t.Fatal(err)
		}
		return dep
	}
	target, foreign := deployment(1, shared.ID, "fd-own"), deployment(other.ID, shared.ID, "fd-foreign")
	instance := func(uuid string, dep *store.Deployment, nodeID uint) {
		t.Helper()
		if _, err := st.CreateInstance(&store.Instance{UUID: uuid, DeploymentID: dep.ID, NodeID: nodeID, State: proto.InstRunning,
			DesiredStateJSON: fmt.Sprintf(`{"uuid":%q,"desired_state":"running"}`, uuid)}); err != nil {
			t.Fatal(err)
		}
	}
	own = []string{"fd-own-one", "fd-own-two", "fd-own-offline"}
	instance(own[0], target, shared.ID)
	instance(own[1], target, shared.ID)
	instance(own[2], target, offline.ID)
	instance("fd-other", foreign, shared.ID)
	instance("fd-other-unrelated", foreign, unrelated.ID)
	if _, err := st.GrantTenantResource(1, shared.ID, 1, store.ResourceTypeNode, []string{store.GrantActionUse}, time.Now().UTC(), nil); err != nil {
		t.Fatal(err)
	}
	if err := st.RevokeTenantResource(1, shared.ID, store.ResourceTypeNode); err != nil {
		t.Fatal(err)
	}
	deleteFor := func(id uint) int {
		return rig.do(rig.session, http.MethodDelete, fmt.Sprintf("/api/v1/deployments/%d?force=true", id), "").Code
	}
	if code := deleteFor(foreign.ID); code != http.StatusNotFound || len(notified) != 0 {
		t.Fatalf("cross-tenant force delete = %d, notified %v", code, notified)
	}
	if code := deleteFor(target.ID); code != http.StatusOK {
		t.Fatalf("own force delete = %d, notified %v", code, notified)
	}
	if len(notified) != 2 || notified[0] != "fd-offline" || notified[1] != "fd-shared" {
		t.Fatalf("cleanup targets = %v; want deduplicated target nodes even after one push fails", notified)
	}
	if _, err := st.GetDeployment(foreign.ID); err != nil {
		t.Fatalf("other tenant deployment: %v", err)
	}
	if err := st.CreateInstances([]*store.Instance{{UUID: "fd-late", DeploymentID: target.ID, NodeID: shared.ID}}, nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("late launch of deleted deployment error = %v", err)
	}
}
