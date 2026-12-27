package store

import (
	"errors"
	"fmt"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/nodelabel"
)

func relatedDeletionFixture(t *testing.T) (*Store, *Model, *Node) {
	t.Helper()
	s := newTestStore(t)
	t.Cleanup(func() { _ = s.Close() })
	m, err := s.UpsertModel(&Model{Source: "local", SourceID: t.Name(), Name: "model"})
	if err != nil {
		t.Fatal(err)
	}
	n, err := s.RegisterNode("related-node", HashToken("token"), "node")
	if err != nil {
		t.Fatal(err)
	}
	return s, m, n
}
func relatedDeployment(t *testing.T, s *Store, m *Model, n *Node, name string, state DeploymentState) *Deployment {
	t.Helper()
	d, err := s.CreateDeployment(&Deployment{TenantID: testTenantID(t, s), Name: name, ServedName: name, ModelID: m.ID, NodeID: n.ID, State: state})
	if err != nil {
		t.Fatal(err)
	}
	return d
}
func TestRelatedModelDeletionOnlyRemovesStoppedDeploymentsWithoutInstances(t *testing.T) {
	for _, tc := range []struct {
		name     string
		state    DeploymentState
		instance string
		ok       bool
	}{
		{"stopped", DeployStopped, "", true}, {"active", DeployActive, "", false}, {"deleting", DeployDeleting, "", false},
		{"stopped_instance", DeployStopped, proto.InstStopped, false}, {"removing_instance", DeployStopped, proto.InstRemoving, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, m, n := relatedDeletionFixture(t)
			d := relatedDeployment(t, s, m, n, tc.name, tc.state)
			if tc.instance != "" {
				if err := s.CreateInstances([]*Instance{{UUID: tc.name, DeploymentID: d.ID, NodeID: n.ID, State: tc.instance}}, nil); err != nil {
					t.Fatal(err)
				}
			}
			plan, err := s.ModelDeletionPlan(m.ID)
			if err != nil || len(plan) != 1 || plan[0].CanDelete != tc.ok {
				t.Fatalf("plan %+v %v", plan, err)
			}
			err = s.DeleteModelWithStoppedDeployments(m.ID, []uint{d.ID})
			if tc.ok {
				if err != nil {
					t.Fatal(err)
				}
				if _, err = s.GetModel(m.ID); !errors.Is(err, ErrNotFound) {
					t.Fatalf("model retained %v", err)
				}
				if _, err = s.GetDeployment(d.ID); !errors.Is(err, ErrNotFound) {
					t.Fatalf("deployment retained %v", err)
				}
				_, usage, err := s.TenantQuota(d.TenantID, QuotaDeployments)
				if err != nil || usage.Reserved+usage.Running != 0 {
					t.Errorf("related deletion quota=%+v err=%v", usage, err)
				}
				var tombstone DeletedDeployment
				if err = s.db.First(&tombstone, d.ID).Error; err != nil || tombstone.Name != d.Name || tombstone.TenantID != d.TenantID {
					t.Fatalf("tombstone %+v %v", tombstone, err)
				}
			} else {
				if !errors.Is(err, ErrStateChanged) {
					t.Fatalf("unsafe deletion error %v", err)
				}
				if _, err = s.GetModel(m.ID); err != nil {
					t.Fatal(err)
				}
				if _, err = s.GetDeployment(d.ID); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
func TestRelatedModelDeletionRejectsNewReferenceAndRollsBack(t *testing.T) {
	s, m, n := relatedDeletionFixture(t)
	old := relatedDeployment(t, s, m, n, "old", DeployStopped)
	if _, err := s.ModelDeletionPlan(m.ID); err != nil {
		t.Fatal(err)
	}
	added := relatedDeployment(t, s, m, n, "added", DeployStopped)
	if err := s.DeleteModelWithStoppedDeployments(m.ID, []uint{old.ID}); !errors.Is(err, ErrReferenced) {
		t.Fatalf("unconfirmed new reference %v", err)
	}
	for _, id := range []uint{old.ID, added.ID} {
		if _, err := s.GetDeployment(id); err != nil {
			t.Fatalf("partial deletion %d: %v", id, err)
		}
	}
	var tombstones int64
	s.db.Model(&DeletedDeployment{}).Count(&tombstones)
	if tombstones != 0 {
		t.Fatal("rolled-back tombstone leaked")
	}
}
func TestRelatedDeletionLateFailureRollsBackAllRows(t *testing.T) {
	s, m, n := relatedDeletionFixture(t)
	d := relatedDeployment(t, s, m, n, "rollback", DeployStopped)
	key, err := s.CreateScopedAPIKey("retained-key", 0, APIKeyScope{Restricted: true, DeploymentIDs: []uint{d.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if identity, ok := s.ResolveAPIKey(key); !ok || !identity.Allows(d.ID) {
		t.Fatal("key fixture did not grant deployment")
	}
	before := s.Bus.Generation("deployment")
	if err := s.db.Exec(`CREATE TRIGGER reject_model_delete BEFORE DELETE ON models BEGIN SELECT RAISE(ABORT, 'injected delete failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteModelWithStoppedDeployments(m.ID, []uint{d.ID}); err == nil {
		t.Fatal("injected failure swallowed")
	}
	if s.Bus.Generation("deployment") != before {
		t.Fatal("rollback published a deletion")
	}
	if identity, ok := s.ResolveAPIKey(key); !ok || !identity.Allows(d.ID) {
		t.Fatal("rollback lost deployment grant")
	}
	if _, err := s.GetDeployment(d.ID); err != nil {
		t.Fatalf("deployment deleted on rollback %v", err)
	}
	var tombstones int64
	s.db.Model(&DeletedDeployment{}).Count(&tombstones)
	if tombstones != 0 {
		t.Fatal("tombstone leaked")
	}
	if err := s.db.Exec(`DROP TRIGGER reject_model_delete`).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteModelWithStoppedDeployments(m.ID, []uint{d.ID}); err != nil {
		t.Fatal(err)
	}
	if s.Bus.Generation("deployment") != before+1 {
		t.Fatal("commit did not publish exactly one deletion")
	}
	if identity, ok := s.ResolveAPIKey(key); ok && identity.Allows(d.ID) {
		t.Fatal("cached grant survived committed deletion")
	}
}
func TestRelatedNodeDeletionFindsEveryExplicitReferenceAndKeepsActive(t *testing.T) {
	s, m, n := relatedDeletionFixture(t)
	primary := relatedDeployment(t, s, m, n, "primary", DeployStopped)
	secondary := relatedDeployment(t, s, m, &Node{ID: n.ID + 99}, "secondary", DeployStopped)
	if err := s.db.Model(&Deployment{}).Where("id = ?", secondary.ID).Update("node_ids", fmt.Sprintf("[%d,%d]", n.ID+99, n.ID)).Error; err != nil {
		t.Fatal(err)
	}
	byRequirement, err := s.CreateDeploymentWithRequirements(&Deployment{TenantID: testTenantID(t, s), Name: "requirement", ServedName: "requirement", ModelID: m.ID, State: DeployStopped}, nodelabel.Requirements{nodelabel.KeyNode: {n.UUID}})
	if err != nil {
		t.Fatal(err)
	}
	active := relatedDeployment(t, s, m, n, "active", DeployActive)
	unrelated := relatedDeployment(t, s, m, &Node{ID: n.ID + 99}, "unrelated", DeployStopped)
	plan, err := s.NodeDeletionPlanForTenant(n.UUID, testTenantID(t, s))
	if err != nil || len(plan) != 4 {
		t.Fatalf("plan %+v %v", plan, err)
	}
	if err := s.DeleteNodeWithStoppedDeploymentsForTenant(n.UUID, []uint{unrelated.ID}, testTenantID(t, s)); !errors.Is(err, ErrStateChanged) {
		t.Fatalf("unrelated deployment deletion %v", err)
	}
	if err := s.DeleteNodeWithStoppedDeploymentsForTenant(n.UUID, []uint{active.ID}, testTenantID(t, s)); !errors.Is(err, ErrStateChanged) {
		t.Fatalf("active deployment deletion %v", err)
	}
	if err := s.DeleteNodeWithStoppedDeploymentsForTenant(n.UUID, []uint{primary.ID, secondary.ID, byRequirement.ID}, testTenantID(t, s)); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint{primary.ID, secondary.ID, byRequirement.ID} {
		if _, err := s.GetDeployment(id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("retained %d: %v", id, err)
		}
	}
	for _, id := range []uint{active.ID, unrelated.ID} {
		if _, err := s.GetDeployment(id); err != nil {
			t.Fatalf("non-selected deleted %d: %v", id, err)
		}
	}
}
func TestRelatedNodeDeletionRechecksInstanceAndRollsBack(t *testing.T) {
	s, m, n := relatedDeletionFixture(t)
	d := relatedDeployment(t, s, m, n, "selected", DeployStopped)
	if _, err := s.NodeDeletionPlanForTenant(n.UUID, testTenantID(t, s)); err != nil {
		t.Fatal(err)
	}
	other := relatedDeployment(t, s, m, n, "other", DeployActive)
	if err := s.CreateInstances([]*Instance{{UUID: "new-reader", DeploymentID: other.ID, NodeID: n.ID, State: proto.InstRunning}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteNodeWithStoppedDeploymentsForTenant(n.UUID, []uint{d.ID}, testTenantID(t, s)); err == nil {
		t.Fatal("new instance did not block node deletion")
	}
	if _, err := s.GetDeployment(d.ID); err != nil {
		t.Fatal("selected deployment lost on failed node deletion")
	}
	if _, err := s.NodeByUUID(n.UUID); err != nil {
		t.Fatal("node lost")
	}
}

func TestRelatedNodeDeletionTransactionRejectsForeignSelection(t *testing.T) {
	s, m, n := relatedDeletionFixture(t)
	tenantID := testTenantID(t, s)
	other, err := s.CreateTenant("node-delete-other", "Other tenant", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	own := relatedDeployment(t, s, m, n, "owned", DeployStopped)
	foreign, err := s.CreateDeployment(&Deployment{TenantID: other.ID, Name: "foreign", ServedName: "foreign", NodeID: n.ID, State: DeployStopped})
	if err != nil {
		t.Fatal(err)
	}
	for _, scope := range []struct {
		tenant uint
		want   error
	}{{tenantID, ErrStateChanged}, {0, ErrTenantContextRequired}} {
		if err := s.DeleteNodeWithStoppedDeploymentsForTenant(n.UUID, []uint{own.ID, foreign.ID}, scope.tenant); !errors.Is(err, scope.want) {
			t.Fatalf("tenant %d deletion error = %v, want %v", scope.tenant, err, scope.want)
		}
	}
	for _, id := range []uint{own.ID, foreign.ID} {
		if _, err := s.GetDeployment(id); err != nil {
			t.Fatalf("deployment %d changed after rejected deletion: %v", id, err)
		}
	}
	if _, err := s.NodeByUUID(n.UUID); err != nil {
		t.Fatal(err)
	}
}
