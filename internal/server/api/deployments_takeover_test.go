package api

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/store"
)

// takeoverFixture seeds one online node and a model; makeServing builds a
// deployment with that many running instances on it, so the readiness the
// handler asks for is the gateway's own ready_replicas (ADR 0094).
func takeoverFixture(t *testing.T) (*apiHandlers, *store.Store, *store.Node, *store.Model) {
	t.Helper()
	st, err := store.Open("file:"+t.Name()+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	node, err := st.RegisterNode("takeover-node", store.HashToken("takeover-node"), "takeover-node")
	if err != nil {
		t.Fatal(err)
	}
	grantTestNode(t, st, node)
	if err := st.SetNodeState(node.UUID, store.NodeStateOnline); err != nil {
		t.Fatal(err)
	}
	model, err := st.UpsertModel(&store.Model{Source: "huggingface", SourceID: "org/takeover", Revision: "main", Name: "org/takeover"})
	if err != nil {
		t.Fatal(err)
	}
	return &apiHandlers{d: Deps{Store: st}}, st, node, model
}

func makeServing(t *testing.T, st *store.Store, node *store.Node, model *store.Model, name, served string, replicas int) *store.Deployment {
	t.Helper()
	dep, err := st.CreateDeployment(&store.Deployment{TenantID: 1, Name: name, ServedName: served, Engine: "vllm", ModelID: model.ID, NodeID: node.ID, Replicas: replicas})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < replicas; i++ {
		uuid := fmt.Sprintf("%s-%d", name, i)
		if _, err := st.CreateInstance(&store.Instance{UUID: uuid, DeploymentID: dep.ID, NodeID: node.ID, State: proto.InstRunning,
			GPUIndexes: fmt.Sprintf("[%d]", i), APIPort: 8000,
			DesiredStateJSON: `{"uuid":"` + uuid + `","desired_state":"running"}`}); err != nil {
			t.Fatal(err)
		}
	}
	return dep
}

// A takeover answers what the gateway answers the moment after: the target
// serves the name, the scoped keys follow it, the source keeps running
// nameless, and both sides get their history entry.
func TestTakeoverMovesNameGrantsAndHistory(t *testing.T) {
	h, st, node, model := takeoverFixture(t)
	a := makeServing(t, st, node, model, "old", "old", 1)
	b := makeServing(t, st, node, model, "new", "new", 1)
	key, err := st.CreateScopedAPIKey("scoped", 0, store.APIKeyScope{Restricted: true, DeploymentIDs: []uint{a.ID}})
	if err != nil {
		t.Fatal(err)
	}

	rec := pdOpsRequest(h.takeoverDeployment, http.MethodPost, b.ID, fmt.Sprintf(`{"from_deployment_id":%d}`, a.ID))
	if rec.Code != http.StatusOK {
		t.Fatalf("takeover = %d %s", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); !strings.Contains(body, `"served_name":"old"`) {
		t.Fatalf("response = %s", body)
	}
	from, _ := st.GetDeployment(a.ID)
	to, _ := st.GetDeployment(b.ID)
	if from.ServedName != "" || to.ServedName != "old" {
		t.Fatalf("names = %q %q", from.ServedName, to.ServedName)
	}
	if id, ok := st.ResolveAPIKey(key); !ok || id.Allows(a.ID) || !id.Allows(b.ID) {
		t.Fatalf("key scope after = %+v %v", id, ok)
	}
	assertEvent := func(deploymentID uint, code, param string) {
		t.Helper()
		events, err := st.DeploymentEvents(deploymentID, 10)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			if event.Code == code && strings.Contains(event.Data, param) {
				return
			}
		}
		t.Fatalf("deployment %d has no %s with %s: %+v", deploymentID, code, param, events)
	}
	assertEvent(b.ID, store.EventServedNameTakenOver, `"from_deployment":"old"`)
	assertEvent(a.ID, store.EventServedNameHandedOver, `"to_deployment":"new"`)
}

// Every refusal is answered before anything moves, with the code the client
// localizes.
func TestTakeoverRefusals(t *testing.T) {
	h, st, node, model := takeoverFixture(t)
	a := makeServing(t, st, node, model, "old", "old", 1)
	b := makeServing(t, st, node, model, "new", "new", 1)

	for _, tc := range []struct {
		name string
		id   uint
		body string
		want int
		code string
	}{
		{"target missing", 999, fmt.Sprintf(`{"from_deployment_id":%d}`, a.ID), http.StatusNotFound, ""},
		{"source missing", b.ID, `{"from_deployment_id":999}`, http.StatusNotFound, ""},
		{"source required", b.ID, `{}`, http.StatusBadRequest, ErrorTakeoverSourceRequired},
		{"self", b.ID, fmt.Sprintf(`{"from_deployment_id":%d}`, b.ID), http.StatusBadRequest, ErrorTakeoverSelf},
		{"unknown field", b.ID, fmt.Sprintf(`{"from_deployment_id":%d,"surprise":1}`, a.ID), http.StatusBadRequest, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := pdOpsRequest(h.takeoverDeployment, http.MethodPost, tc.id, tc.body)
			if rec.Code != tc.want {
				t.Fatalf("%s = %d %s, want %d", tc.name, rec.Code, rec.Body.String(), tc.want)
			}
			if tc.code != "" && !strings.Contains(rec.Body.String(), `"code":"`+tc.code+`"`) {
				t.Fatalf("%s body = %s, want code %s", tc.name, rec.Body.String(), tc.code)
			}
		})
	}

	// A target that cannot answer the name yet is refused: not active, or
	// active without a replica the gateway would route to.
	stopped, err := st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "stopped", ServedName: "stopped", State: store.DeployStopped, Engine: "vllm", ModelID: model.ID, NodeID: node.ID, Replicas: 1})
	if err != nil {
		t.Fatal(err)
	}
	if rec := pdOpsRequest(h.takeoverDeployment, http.MethodPost, stopped.ID, fmt.Sprintf(`{"from_deployment_id":%d}`, a.ID)); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), ErrorTakeoverTargetNotReady) {
		t.Fatalf("stopped target = %d %s", rec.Code, rec.Body.String())
	}
	noReplica := makeServing(t, st, node, model, "empty", "empty", 0)
	if rec := pdOpsRequest(h.takeoverDeployment, http.MethodPost, noReplica.ID, fmt.Sprintf(`{"from_deployment_id":%d}`, a.ID)); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), ErrorTakeoverTargetNotReady) {
		t.Fatalf("replicaless target = %d %s", rec.Code, rec.Body.String())
	}

	// A nameless source has nothing to give; a deleting deployment is out of
	// the move on either side.
	nameless := makeServing(t, st, node, model, "nameless", "", 1)
	if rec := pdOpsRequest(h.takeoverDeployment, http.MethodPost, b.ID, fmt.Sprintf(`{"from_deployment_id":%d}`, nameless.ID)); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), ErrorTakeoverSourceNoName) {
		t.Fatalf("nameless source = %d %s", rec.Code, rec.Body.String())
	}
	deleting := makeServing(t, st, node, model, "going", "going", 1)
	if err := st.SetDeploymentState(deleting.ID, store.DeployDeleting); err != nil {
		t.Fatal(err)
	}
	if rec := pdOpsRequest(h.takeoverDeployment, http.MethodPost, b.ID, fmt.Sprintf(`{"from_deployment_id":%d}`, deleting.ID)); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), ErrorDeploymentDeleting) {
		t.Fatalf("deleting source = %d %s", rec.Code, rec.Body.String())
	}
	if rec := pdOpsRequest(h.takeoverDeployment, http.MethodPost, deleting.ID, fmt.Sprintf(`{"from_deployment_id":%d}`, a.ID)); rec.Code != http.StatusConflict {
		t.Fatalf("deleting target = %d %s", rec.Code, rec.Body.String())
	}

	// Nothing moved.
	from, _ := st.GetDeployment(a.ID)
	to, _ := st.GetDeployment(b.ID)
	if from.ServedName != "old" || to.ServedName != "new" {
		t.Fatalf("names moved by a refusal: %q %q", from.ServedName, to.ServedName)
	}
}

// The route is behind the same session middleware as every management
// route: no token, no takeover.
func TestTakeoverRequiresAuthentication(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	if rec := rig.do("", http.MethodPost, "/api/v1/deployments/1/takeover", `{"from_deployment_id":2}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated = %d %s", rec.Code, rec.Body.String())
	}
}
