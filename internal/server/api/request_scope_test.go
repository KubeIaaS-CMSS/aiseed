package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/server/modelmeta"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestResourceReadersRequireTenantContext(t *testing.T) {
	rig := newTokenRig(t)
	defer rig.st.Close()
	st := rig.st
	h := &apiHandlers{d: Deps{Store: st, FetchModelMeta: func(context.Context, string, string, string, string, []string) (*modelmeta.Meta, error) {
		return nil, errors.New("offline")
	}}}
	tenant, err := st.DefaultTenant()
	if err != nil {
		t.Fatal(err)
	}
	model, err := st.UpsertModel(&store.Model{TenantID: tenant.ID, Source: "local", SourceID: "private"})
	if err != nil {
		t.Fatal(err)
	}
	node, _, err := st.CreateNodePending("private-node", "agent_dial")
	if err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeployment(&store.Deployment{TenantID: tenant.ID, Name: "private", ModelID: model.ID})
	if err != nil {
		t.Fatal(err)
	}
	inst, err := st.CreateInstance(&store.Instance{UUID: "private-instance", DeploymentID: dep.ID, NodeID: node.ID})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	check := func(name string, err error) {
		t.Helper()
		if !errors.Is(err, store.ErrTenantContextRequired) {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, err = h.nodeForContext(ctx, node.UUID, store.GrantActionRead)
	check("node", err)
	_, err = h.nodeForTenantIDByID(node.ID, 0)
	check("node by id", err)
	_, err = h.modelForRequest(ctx, model.ID)
	check("model", err)
	_, err = h.modelsForRequest(ctx)
	check("models", err)
	_, err = h.deploymentForRequest(ctx, dep.ID)
	check("deployment", err)
	_, err = h.instanceForRequest(ctx, inst.UUID)
	check("instance", err)
	if h.tenantNodeReadAllowed(ctx, node.ID) || h.deploymentVisibleForRequest(ctx, dep.ID) {
		t.Error("missing context granted visibility")
	}
	for _, test := range []struct {
		name    string
		handler http.HandlerFunc
		body    string
	}{
		{"playground", h.playgroundModels, ""},
		{"quick registration", h.quickRegisterModel, `{"source":"huggingface","source_id":"acme/hidden"}`},
	} {
		w := httptest.NewRecorder()
		test.handler(w, httptest.NewRequest("POST", "/", strings.NewReader(test.body)))
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), ErrorTenantContextRequired) {
			t.Errorf("%s: %d %.150s", test.name, w.Code, w.Body.String())
		}
	}
	if _, err := st.FindModelArtifactForTenant(tenant.ID, "acme/hidden", "huggingface", "", ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unexpected model: %v", err)
	}
}

func TestUnownedInstanceCannotReturnLaunchFacts(t *testing.T) {
	h := newLaunchFactsHarness(t, "unowned-launch")
	for _, uuid := range []string{"no-parent", "deleted-parent"} {
		var id uint
		if uuid == "deleted-parent" {
			id = 999
		}
		// Simulate legacy rows; CreateInstance rejects missing deployments.
		if err := h.store.DB().Create(&store.Instance{UUID: uuid, DeploymentID: id}).Error; err != nil {
			t.Fatal(err)
		}
		rec := h.request(http.MethodGet, "/api/v1/instances/"+uuid+"/launch-facts", true)
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "runtime_observation") {
			t.Errorf("%s: %d %s", uuid, rec.Code, rec.Body)
		}
	}
}
