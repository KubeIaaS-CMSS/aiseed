package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/internal/server/provision"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestRelatedNodeDeletionDoesNotReadOrCascadeAcrossTenants(t *testing.T) {
	calls := 0
	rig := newTokenRig(t, func(d *Deps) {
		d.NodeInstaller = nodeUninstallerStub{uninstall: func(context.Context, provision.SSHProbeRequest) error {
			calls++
			return errors.New("unexpected uninstall")
		}}
	})
	t.Cleanup(func() { _ = rig.st.Close() })
	other, err := rig.st.CreateTenant("another-node-tenant", "Another tenant", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	node, err := rig.st.RegisterNode("tenant-shared-cascade", "hash", "Shared node")
	if err != nil {
		t.Fatal(err)
	}
	grantTestNode(t, rig.st, node)
	if _, err := rig.st.GrantTenantResource(other.ID, node.ID, 0, store.ResourceTypeNode, []string{store.GrantActionManage}, time.Time{}, nil); err != nil {
		t.Fatal(err)
	}
	create := func(tenant uint, name string) *store.Deployment {
		t.Helper()
		d, err := rig.st.CreateDeployment(&store.Deployment{TenantID: tenant, Name: name, ServedName: name, NodeID: node.ID, State: store.DeployStopped})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	own, foreign := create(1, "own-stopped-deployment"), create(other.ID, "other-tenant-private-name")
	path := "/api/v1/nodes/" + node.UUID
	preview := rig.do(rig.session, http.MethodGet, path+"/deletion-preview", "")
	if preview.Code != http.StatusOK || !strings.Contains(preview.Body.String(), own.Name) || strings.Contains(preview.Body.String(), foreign.Name) ||
		!strings.Contains(preview.Body.String(), fmt.Sprintf(`"eligible_ids":[%d]`, own.ID)) {
		t.Fatalf("preview crossed tenant ownership: %d %s", preview.Code, preview.Body)
	}
	deleteSelected := func(session string, id uint) (int, string) {
		t.Helper()
		res := platformTestNodeOperation(t, rig.h, session, auth.PlatformNodeDelete, node.UUID, http.MethodDelete, fmt.Sprintf("%s?cascade_deployment_ids=%d", path, id), "")
		return res.Code, res.Body.String()
	}
	code, body := deleteSelected(rig.session, foreign.ID)
	unknownCode, unknown := deleteSelected(rig.session, foreign.ID+1000)
	if code != http.StatusConflict || code != unknownCode || body != unknown || !strings.Contains(body, messages.ErrorRelatedDeploymentChanged) || calls != 0 {
		t.Fatalf("foreign cascade reached the node or disclosed existence: %d %s; %d %s; calls=%d", code, body, unknownCode, unknown, calls)
	}
	if _, err := rig.st.GetDeployment(foreign.ID); err != nil {
		t.Fatal(err)
	}
	signer, err := auth.NewTokenSigner("tenant-viewer-fixture", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := managementSessionTestToken(t, rig.st, signer, auth.Claims{Username: "viewer-platform-admin", Role: "admin", TenantRole: auth.TenantRoleViewer})
	if err != nil {
		t.Fatal(err)
	}
	viewerRouter := Router(Deps{Store: rig.st, AuthSigner: signer})
	if out := platformTestNodeOperation(t, viewerRouter, viewer, auth.PlatformNodeDelete, node.UUID, http.MethodDelete, fmt.Sprintf("%s?cascade_deployment_ids=%d", path, own.ID), ""); out.Code != http.StatusForbidden {
		t.Fatalf("account admin overrode tenant viewer: %d %s", out.Code, out.Body)
	}
	if out := platformTestNodeOperation(t, rig.h, rig.session, auth.PlatformNodeDelete, node.UUID, http.MethodDelete, fmt.Sprintf("%s?force=true&cascade_deployment_ids=%d", path, own.ID), ""); out.Code != http.StatusOK {
		t.Fatalf("own stopped deployment cannot be removed: %d %s", out.Code, out.Body)
	}
	if _, err := rig.st.GetDeployment(own.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("selected deployment was not removed: %v", err)
	}
	if _, err := rig.st.GetDeployment(foreign.ID); err != nil {
		t.Fatalf("unselected foreign deployment was removed: %v", err)
	}
}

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
	d, err := rig.st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "stopped", ServedName: "stopped", ModelID: m.ID, State: store.DeployStopped})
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
	d, err := rig.st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "stopped", ServedName: "stopped", ModelID: m.ID, State: store.DeployStopped})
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
	d, err := st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "stopped", ServedName: "stopped", NodeID: n.ID, State: store.DeployStopped})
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
	d, err := st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "stopped", ServedName: "stopped", NodeID: n.ID, State: store.DeployStopped})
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
	d, err := st.CreateDeployment(&store.Deployment{TenantID: 1, Name: "active", ServedName: "active", NodeID: n.ID, State: store.DeployActive})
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
