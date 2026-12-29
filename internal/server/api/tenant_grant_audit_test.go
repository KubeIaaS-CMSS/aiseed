package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/store"
)

func TestTenantGrantMutationIsScopedAndAuditsTheCaller(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	admin, ok := rig.st.VerifyUser("admin", testPassword)
	if !ok {
		t.Fatal("bootstrap credentials rejected")
	}
	otherTenant, err := rig.st.CreateTenant("other-grant", "Other grant", admin.ID, admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	createGrant := func(tenantID uint, name string) uint {
		t.Helper()
		node, err := rig.st.RegisterNode(name, "token-"+name, name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rig.st.GrantTenantResource(tenantID, node.ID, admin.ID, store.ResourceTypeNode,
			[]string{store.GrantActionRead, store.GrantActionUse}, time.Now().UTC(), nil); err != nil {
			t.Fatal(err)
		}
		return node.ID
	}
	own := createGrant(1, "own-node")
	foreign := createGrant(otherTenant.ID, "foreign-node")
	const grants = "/api/v1/tenant/grants"
	put := func(node uint, actions string) string {
		return `{"resource_id":` + stringID(node) + `,"resource_type":"node","actions":` + actions + `}`
	}
	del := func(node uint) string { return grants + "/" + stringID(node) + "?resource_type=node" }
	preview := func(node uint) string {
		return grants + "/" + stringID(node) + "/revocation-preview?resource_type=node"
	}
	for _, tc := range []struct {
		id     uint
		status int
		body   string
	}{
		{0, http.StatusBadRequest, ""},
		{own, http.StatusOK, `{"deployments":[],"instances":0}`},
		{foreign, http.StatusNotFound, `{"code":"TENANT_RESOURCE_NOT_FOUND","error":"tenant resource not found"}`},
		{foreign + 100000, http.StatusNotFound, `{"code":"TENANT_RESOURCE_NOT_FOUND","error":"tenant resource not found"}`},
	} {
		rec := rig.do(rig.session, http.MethodGet, preview(tc.id), "")
		if rec.Code != tc.status || (tc.body != "" && strings.TrimSpace(rec.Body.String()) != tc.body) {
			t.Fatalf("preview %d: %d %s", tc.id, rec.Code, rec.Body)
		}
		if tc.status == http.StatusOK && rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("preview must not be cached")
		}
	}
	for _, id := range []uint{foreign, foreign + 100000} {
		remove := rig.do(rig.session, http.MethodDelete, del(id), "")
		narrow := rig.do(rig.session, http.MethodPut, grants, put(id, `["read"]`))
		if remove.Code != http.StatusNotFound || narrow.Code != http.StatusNotFound ||
			strings.TrimSpace(remove.Body.String()) != `{"code":"TENANT_RESOURCE_NOT_FOUND","error":"tenant resource not found"}` ||
			remove.Body.String() != narrow.Body.String() {
			t.Fatal("foreign and unknown grants must have the same generic 404")
		}
	}
	if rec := rig.do(rig.session, http.MethodPut, grants, put(own, `["manage"]`)); rec.Code != http.StatusForbidden {
		t.Fatalf("tenant admin could widen their grant: %d %s", rec.Code, rec.Body)
	}
	if rec := rig.do(rig.session, http.MethodPut, grants, put(own, `["read"]`)); rec.Code != http.StatusOK {
		t.Fatalf("narrow own grant returned %d %s", rec.Code, rec.Body)
	}
	if rec := rig.do(rig.session, http.MethodDelete, del(own), ""); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke own grant returned %d %s", rec.Code, rec.Body)
	}
	for _, check := range []struct {
		tenantID uint
		nodeID   uint
		allowed  bool
	}{{1, own, false}, {otherTenant.ID, foreign, true}} {
		got, err := rig.st.TenantHasResourceAction(check.tenantID, store.ResourceTypeNode, check.nodeID, store.GrantActionRead, time.Now().UTC())
		if err != nil || got != check.allowed {
			t.Fatalf("grant scope after mutation: allowed=%v err=%v", got, err)
		}
	}
	var audit []store.AuditEvent
	err = rig.st.DB().Where("tenant_id = 1 AND resource_type = ? AND resource_id = ? AND correlation_id <> ''",
		store.ResourceTypeNode, stringID(own)).Order("id ASC").Find(&audit).Error
	if err != nil || len(audit) != 2 || audit[0].Action != "grant.upsert" || audit[1].Action != "grant.revoke" ||
		audit[0].CorrelationID == audit[1].CorrelationID {
		t.Fatalf("missing separate correlated grant audit events: %v", err)
	}
	for _, event := range audit {
		if event.ActorTenantID != 1 || event.ActorUserID != admin.ID || event.PrincipalKind != "management_session" || event.ResultCode != "OK" {
			t.Fatal("grant audit did not identify the requester")
		}
	}
}
