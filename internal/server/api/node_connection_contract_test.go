package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestManagedNodesCannotUseHostInstallerAddresses(t *testing.T) {
	st, signer, admin := monitorTestToken(t)
	for _, managed := range []struct {
		name   string
		fields map[string]any
	}{
		{"kubernetes", map[string]any{"kube_cluster_id": 123}},
		{"slurm_entry", map[string]any{"slurm_cluster_id": 123}},
		{"slurm_agent", map[string]any{"slurm_node": "compute1"}},
	} {
		for _, mode := range []string{"agent_dial", "server_dial"} {
			t.Run(managed.name+"/"+mode, func(t *testing.T) {
				node, _, err := st.CreateNodePending(managed.name, mode)
				if err != nil {
					t.Fatal(err)
				}
				fields := map[string]any{"server_url": "https://saved.example"}
				for k, v := range managed.fields {
					fields[k] = v
					if k == "slurm_cluster_id" {
						fields[k] = node.ID + 100
					}
				}
				if err := st.DB().Model(&store.Node{}).Where("id = ?", node.ID).Updates(fields).Error; err != nil {
					t.Fatal(err)
				}
				node, err = st.NodeByUUID(node.UUID)
				if err != nil {
					t.Fatal(err)
				}
				if nodeServerURLEditable(node) || nodeServerDialAddressEditable(node) || nodeInstallCommandFor(node) != "" {
					t.Fatal("managed node gained host install configuration")
				}
				router := Router(Deps{Store: st, AuthSigner: signer})
				for _, request := range []struct{ suffix, body, code string }{
					{"server-url", `{"server_url":"https://replacement.example"}`, ErrorServerURLNotApplicable},
					{"server-dial-address", `{"host_address":"192.0.2.10"}`, ErrorServerDialAddressNotApplicable},
				} {
					req := httptest.NewRequest(http.MethodPut, "/api/v1/nodes/"+node.UUID+"/"+request.suffix, strings.NewReader(request.body))
					req.Header.Set("Authorization", "Bearer "+admin)
					rec := httptest.NewRecorder()
					router.ServeHTTP(rec, req)
					var wire struct {
						Code string `json:"code"`
					}
					if err := json.Unmarshal(rec.Body.Bytes(), &wire); err != nil {
						t.Fatal(err)
					}
					if rec.Code != http.StatusConflict || wire.Code != request.code {
						t.Fatalf("%s: status %d code %s", request.suffix, rec.Code, wire.Code)
					}
				}
			})
		}
	}
}

func TestNodeAddressRoutesRejectUnsupportedMethods(t *testing.T) {
	st, signer, admin := monitorTestToken(t)
	router := Router(Deps{Store: st, AuthSigner: signer})
	for _, suffix := range []string{"server-url", "server-dial-address"} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/nodes/missing/"+suffix, strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+admin)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s status=%d", suffix, rec.Code)
		}
	}
}

func TestNodeAddressFieldsHaveExactWireNamesAndRoundTrip(t *testing.T) {
	node := dto.Node{ServerURL: "https://saved.example", AgentServerURL: "https://observed.example", ServerURLEditable: true, ServerDialAddressEditable: true, ServerDialAddress: "192.0.2.10:18800"}
	raw, err := json.Marshal(node)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	expected := map[string]string{
		"server_url": `"https://saved.example"`, "agent_server_url": `"https://observed.example"`,
		"server_url_editable": `true`, "server_dial_address_editable": `true`, "server_dial_address": `"192.0.2.10:18800"`,
	}
	for k, v := range expected {
		if string(wire[k]) != v {
			t.Fatalf("%s=%s want %s", k, wire[k], v)
		}
	}
	if _, ok := wire["token"]; ok {
		t.Fatal("node address response exposed token")
	}
	var round dto.Node
	if err := json.Unmarshal(raw, &round); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(round, node) {
		t.Fatal("node address round trip lost facts")
	}
}

func TestNodeAddressEditabilityIsNotOfferedToMembers(t *testing.T) {
	st, signer, admin := monitorTestToken(t)
	member, err := managementSessionTestToken(t, st, signer, auth.Claims{Username: "member", Role: "user"})
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"agent_dial", "server_dial"} {
		node, _, err := st.CreateNodePending("saved-"+mode, mode)
		if err != nil {
			t.Fatal(err)
		}
		grantTestNode(t, st, node)
		if err := st.SetNodeServerURL(node.UUID, "https://saved.example"); err != nil {
			t.Fatal(err)
		}
		router := Router(Deps{Store: st, AuthSigner: signer})
		check := func(row map[string]json.RawMessage) {
			t.Helper()
			for _, key := range []string{"server_url_editable", "server_dial_address_editable", "token"} {
				if _, ok := row[key]; ok {
					t.Fatalf("member received %s in %s", key, mode)
				}
			}
		}
		for _, request := range []struct {
			method, path, body string
			list               bool
			wantStatus         int
		}{
			{http.MethodGet, "/api/v1/nodes/" + node.UUID, "", false, http.StatusOK},
			{http.MethodGet, "/api/v1/nodes", "", true, http.StatusOK},
			{http.MethodGet, "/api/v1/nodes?page=1&page_size=20", "", true, http.StatusOK},
			{http.MethodPatch, "/api/v1/nodes/" + node.UUID + "/name", `{"name":"renamed"}`, false, http.StatusForbidden},
		} {
			req := httptest.NewRequest(request.method, request.path, strings.NewReader(request.body))
			req.Header.Set("Authorization", "Bearer "+member)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != request.wantStatus {
				t.Fatalf("%s %s status=%d", request.method, request.path, rec.Code)
			}
			if request.wantStatus != http.StatusOK {
				continue
			}
			if request.list {
				var page struct {
					Items []map[string]json.RawMessage `json:"items"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
					t.Fatal(err)
				}
				if len(page.Items) == 0 {
					t.Fatal("empty member list")
				}
				for _, row := range page.Items {
					check(row)
				}
			} else {
				var row map[string]json.RawMessage
				if err := json.Unmarshal(rec.Body.Bytes(), &row); err != nil {
					t.Fatal(err)
				}
				check(row)
			}
		}
		// Admin rows retain the resource's applicable edit action on both lists.
		for _, path := range []string{"/api/v1/nodes", "/api/v1/nodes?page=1&page_size=20"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("Authorization", "Bearer "+admin)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatal(rec.Code)
			}
			var page struct {
				Items []map[string]json.RawMessage `json:"items"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
				t.Fatal(err)
			}
			key := "server_url_editable"
			if mode == "server_dial" {
				key = "server_dial_address_editable"
			}
			found := false
			for _, row := range page.Items {
				if string(row["uuid"]) == `"`+node.UUID+`"` {
					found = true
					if string(row[key]) != "true" {
						t.Fatalf("admin lost %s", key)
					}
				}
			}
			if !found {
				t.Fatal("missing admin row")
			}
		}
	}
}
