package store

import (
	"errors"
	"testing"
)

// A takeover moves the name and the grants as one: the source keeps running
// without a name, the target answers under it, and a key scoped to the
// source allows the target on its next request (ADR 0094).
func TestTransferServedNameMovesNameAndGrants(t *testing.T) {
	calls := countSlowChecks(t)
	st := openAPIKeyStore(t)
	a := scopeTestDeployment(t, st, "old")
	b := scopeTestDeployment(t, st, "new")
	key, err := st.CreateScopedAPIKey("scoped", 0, APIKeyScope{Restricted: true, DeploymentIDs: []uint{a}})
	if err != nil {
		t.Fatal(err)
	}
	if id, ok := st.ResolveAPIKey(key); !ok || !id.Allows(a) {
		t.Fatalf("before: %+v %v", id, ok)
	}

	name, prefixes, err := st.TransferServedName(a, b)
	if err != nil {
		t.Fatal(err)
	}
	if name != "old" || len(prefixes) != 1 {
		t.Fatalf("name = %q prefixes = %v", name, prefixes)
	}
	from, err := st.GetDeployment(a)
	if err != nil {
		t.Fatal(err)
	}
	to, err := st.GetDeployment(b)
	if err != nil {
		t.Fatal(err)
	}
	if from.ServedName != "" || to.ServedName != "old" {
		t.Fatalf("from.ServedName = %q to.ServedName = %q", from.ServedName, to.ServedName)
	}
	if id, _ := st.ResolveAPIKey(key); id.Allows(a) || !id.Allows(b) {
		t.Fatalf("after: %+v", id)
	}
	if calls.Load() != 2 {
		t.Fatalf("slow checks = %d, the takeover must drop the cached scope", calls.Load())
	}
	// The name routes to the target now; the nameless source answers nothing.
	if deps, err := st.DeploymentsServingName("old"); err != nil || len(deps) != 1 || deps[0].ID != b {
		t.Fatalf("serving old: %+v %v", deps, err)
	}
	if deps, err := st.DeploymentsServingName("new"); err != nil || len(deps) != 0 {
		t.Fatalf("the target's former name is released: %+v %v", deps, err)
	}
}

// A key scoped to both deployments keeps a single grant row, on the target:
// the move dedups what a plain update would collide on.
func TestTransferServedNameDedupsKeysScopedToBoth(t *testing.T) {
	st := openAPIKeyStore(t)
	a := scopeTestDeployment(t, st, "old")
	b := scopeTestDeployment(t, st, "new")
	if _, err := st.CreateScopedAPIKey("both", 0, APIKeyScope{Restricted: true, DeploymentIDs: []uint{a, b}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.TransferServedName(a, b); err != nil {
		t.Fatal(err)
	}
	var rows []APIKeyDeployment
	if err := st.db.Where("deployment_id IN ?", []uint{a, b}).Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].DeploymentID != b {
		t.Fatalf("grants after = %+v, want one row on %d", rows, b)
	}
}

// Every refusal leaves both deployments and every grant exactly as they
// were: the checks run before the first write, inside the transaction.
func TestTransferServedNameRefusalsMoveNothing(t *testing.T) {
	st := openAPIKeyStore(t)
	a := scopeTestDeployment(t, st, "old")
	b := scopeTestDeployment(t, st, "new")
	key, err := st.CreateScopedAPIKey("scoped", 0, APIKeyScope{Restricted: true, DeploymentIDs: []uint{a}})
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := st.TransferServedName(a, a); !errors.Is(err, ErrTakeoverSelf) {
		t.Fatalf("self: %v", err)
	}
	if _, _, err := st.TransferServedName(a, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing target: %v", err)
	}
	if _, _, err := st.TransferServedName(999, b); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing source: %v", err)
	}

	// A nameless source has nothing to give.
	nameless, err := st.CreateDeployment(&Deployment{TenantID: testTenantID(t, st), Name: "nameless"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.TransferServedName(nameless.ID, a); !errors.Is(err, ErrTakeoverNoName) {
		t.Fatalf("nameless source: %v", err)
	}

	// A deleting deployment is out of the move, on either side.
	deleting, err := st.CreateDeployment(&Deployment{TenantID: testTenantID(t, st), Name: "going", ServedName: "going", State: DeployDeleting})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.TransferServedName(deleting.ID, b); !errors.Is(err, ErrStateChanged) {
		t.Fatalf("deleting source: %v", err)
	}
	if _, _, err := st.TransferServedName(a, deleting.ID); !errors.Is(err, ErrStateChanged) {
		t.Fatalf("deleting target: %v", err)
	}

	from, _ := st.GetDeployment(a)
	to, _ := st.GetDeployment(b)
	if from.ServedName != "old" || to.ServedName != "new" {
		t.Fatalf("names moved by a refusal: %q %q", from.ServedName, to.ServedName)
	}
	if id, _ := st.ResolveAPIKey(key); !id.Allows(a) || id.Allows(b) {
		t.Fatalf("grants moved by a refusal: %+v", id)
	}
}

// The reverse move is the rollback: the target hands the name back, and the
// scoped keys follow it again.
func TestTransferServedNameReverseIsTheRollback(t *testing.T) {
	st := openAPIKeyStore(t)
	a := scopeTestDeployment(t, st, "old")
	b := scopeTestDeployment(t, st, "new")
	key, err := st.CreateScopedAPIKey("scoped", 0, APIKeyScope{Restricted: true, DeploymentIDs: []uint{a}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.TransferServedName(a, b); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.TransferServedName(b, a); err != nil {
		t.Fatal(err)
	}
	from, _ := st.GetDeployment(a)
	to, _ := st.GetDeployment(b)
	if from.ServedName != "old" || to.ServedName != "" {
		t.Fatalf("after rollback: %q %q", from.ServedName, to.ServedName)
	}
	if id, _ := st.ResolveAPIKey(key); !id.Allows(a) || id.Allows(b) {
		t.Fatalf("grants after rollback: %+v", id)
	}
}
