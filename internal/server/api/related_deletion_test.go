package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/provision"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestRelatedDeletionPreviewAuthenticationMethodsAndMissing(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	for _, path := range []string{"/api/v1/models/999/deletion-preview", "/api/v1/nodes/missing/deletion-preview"} {
		for _, tc := range []struct {
			method, token string
			status        int
		}{{"GET", "", 401}, {"GET", rig.session, 404}, {"POST", rig.session, 405}} {
			rec := rig.do(tc.token, tc.method, path, "")
			if rec.Code != tc.status {
				t.Fatalf("%s %s got%d %s", tc.method, path, rec.Code, rec.Body.String())
			}
		}
	}
}
func TestRelatedModelDeletionPreviewAndExplicitSelectionWire(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	m, err := rig.st.UpsertModel(&store.Model{Source: "local", SourceID: "selected", Name: "selected"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := rig.st.CreateDeployment(&store.Deployment{Name: "stopped", ServedName: "stopped", ModelID: m.ID, State: store.DeployStopped})
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/v1/models/%d", m.ID)
	rec := rig.do(rig.session, "GET", path+"/deletion-preview", "")
	var got map[string]json.RawMessage
	if err = json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 200 || len(got) != 5 || string(got["can_delete"]) != "false" || string(got["can_delete_with_related"]) != "true" || string(got["eligible_ids"]) != fmt.Sprintf("[%d]", d.ID) || string(got["limit"]) != "100" {
		t.Fatalf("wire %d %s", rec.Code, rec.Body.String())
	}
	var rows []map[string]any
	if err = json.Unmarshal(got["related_deployments"], &rows); err != nil || len(rows) != 1 || len(rows[0]) != 5 || rows[0]["can_delete"] != true || rows[0]["instance_count"] != float64(0) {
		t.Fatalf("rows %s err%v", got["related_deployments"], err)
	}
	for _, query := range []string{"?cascade_deployment_ids=", "?cascade_deployment_ids=0", "?cascade_deployment_ids=-1", "?cascade_deployment_ids=1,1", "?cascade_deployment_ids=1&cascade_deployment_ids=2", "?cascade_deployment_ids=abc"} {
		if bad := rig.do(rig.session, "DELETE", path+query, ""); bad.Code != 400 || !strings.Contains(bad.Body.String(), `"code":"RELATED_DEPLOYMENT_IDS_INVALID"`) {
			t.Fatalf("query %s: %d %s", query, bad.Code, bad.Body.String())
		}
	}
	if rec = rig.do(rig.session, "DELETE", path, ""); rec.Code != 409 {
		t.Fatalf("implicit cascade %d %s", rec.Code, rec.Body.String())
	}
	if rec = rig.do(rig.session, "DELETE", path+fmt.Sprintf("?cascade_deployment_ids=%d", d.ID), ""); rec.Code != 204 {
		t.Fatalf("explicit delete %d %s", rec.Code, rec.Body.String())
	}
	if _, err = rig.st.GetDeployment(d.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deployment remains %v", err)
	}
}
func TestRelatedModelDeletionRejectsInstanceAddedAfterPreview(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	m, err := rig.st.UpsertModel(&store.Model{Source: "local", SourceID: "changed"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := rig.st.CreateDeployment(&store.Deployment{Name: "stopped", ServedName: "stopped", ModelID: m.ID, State: store.DeployStopped})
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/v1/models/%d", m.ID)
	if rec := rig.do(rig.session, "GET", path+"/deletion-preview", ""); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if err = rig.st.CreateInstances([]*store.Instance{{UUID: "late", DeploymentID: d.ID, State: proto.InstStopped}}, nil); err != nil {
		t.Fatal(err)
	}
	rec := rig.do(rig.session, "DELETE", path+fmt.Sprintf("?cascade_deployment_ids=%d", d.ID), "")
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), `"code":"RELATED_DEPLOYMENT_CHANGED"`) {
		t.Fatalf("changed %d %s", rec.Code, rec.Body.String())
	}
}
func TestRelatedNodeDeletionUninstallFailureRetainsSelectedDeployments(t *testing.T) {
	st, n := nodeDeleteFixture(t)
	d, err := st.CreateDeployment(&store.Deployment{Name: "stopped", ServedName: "stopped", NodeID: n.ID, State: store.DeployStopped})
	if err != nil {
		t.Fatal(err)
	}
	h := apiHandlers{d: Deps{Store: st, NodeInstaller: nodeUninstallerStub{uninstall: func(context.Context, provision.SSHProbeRequest) error { return errors.New("unconfirmed") }}}}
	rec := deleteNodeRequest(&h, n.UUID, fmt.Sprintf("?cascade_deployment_ids=%d", d.ID))
	if rec.Code != 409 {
		t.Fatalf("delete%d %s", rec.Code, rec.Body.String())
	}
	if _, err = st.GetDeployment(d.ID); err != nil {
		t.Fatal("deployment removed before uninstall confirmed")
	}
}
func TestRelatedNodeDeletionRechecksAfterSSH(t *testing.T) {
	st, n := nodeDeleteFixture(t)
	d, err := st.CreateDeployment(&store.Deployment{Name: "stopped", ServedName: "stopped", NodeID: n.ID, State: store.DeployStopped})
	if err != nil {
		t.Fatal(err)
	}
	called := false
	h := apiHandlers{d: Deps{Store: st, NodeInstaller: nodeUninstallerStub{uninstall: func(context.Context, provision.SSHProbeRequest) error {
		called = true
		return st.SetDeploymentState(d.ID, store.DeployActive)
	}}}}
	rec := deleteNodeRequest(&h, n.UUID, fmt.Sprintf("?cascade_deployment_ids=%d", d.ID))
	if rec.Code != 409 || !called || !strings.Contains(rec.Body.String(), `"code":"RELATED_DEPLOYMENT_CHANGED"`) {
		t.Fatalf("recheck %d %s called%v", rec.Code, rec.Body.String(), called)
	}
	if _, err = st.GetDeployment(d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = st.NodeByUUID(n.UUID); err != nil {
		t.Fatal(err)
	}
}
func TestRelatedNodeDeletionRejectsIneligibleBeforeSSH(t *testing.T) {
	st, n := nodeDeleteFixture(t)
	d, err := st.CreateDeployment(&store.Deployment{Name: "active", ServedName: "active", NodeID: n.ID, State: store.DeployActive})
	if err != nil {
		t.Fatal(err)
	}
	h := apiHandlers{d: Deps{Store: st, NodeInstaller: nodeUninstallerStub{uninstall: func(context.Context, provision.SSHProbeRequest) error {
		t.Error("ineligible request uninstalled agent")
		return nil
	}}}}
	rec := deleteNodeRequest(&h, n.UUID, fmt.Sprintf("?cascade_deployment_ids=%d", d.ID))
	if rec.Code != 409 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}
