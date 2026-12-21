package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLocalDirectoryForceRechecksPhysicalFacts(t *testing.T) {
	for _, tc := range []struct {
		name, facts string
		readError   bool
		force       bool
		status      int
	}{
		{"normal unknown layout", `{"has_payload":true}`, false, false, http.StatusBadRequest},
		{"force unknown layout", `{"has_payload":true}`, false, true, http.StatusCreated},
		{"force unreadable", `{"has_payload":true}`, true, true, http.StatusBadRequest},
		{"force empty", `{"has_payload":false}`, false, true, http.StatusBadRequest},
		{"force unfinished", `{"has_payload":true,"unfinished_download":"weights.part"}`, false, true, http.StatusBadRequest},
		{"force old agent", `null`, false, true, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, st := registerPathRig(t, "directory_force_"+strings.ReplaceAll(tc.name, " ", "_"), func(params map[string]any) string {
				if params["inspect_directory"] != true || params["inspect_metadata"] != true {
					t.Fatalf("missing physical or recognition request: %v", params)
				}
				return `{"path":"/models/example","size_bytes":7,"metadata":{"read_error":` + fmt.Sprint(tc.readError) + `},"directory":` + tc.facts + `}`
			})
			rec := httptest.NewRecorder()
			body := fmt.Sprintf(`{"node_uuid":"node-1","path":"/models/example","force":%t}`, tc.force)
			h.registerLocalModel(rec, httptest.NewRequest(http.MethodPost, "/api/v1/models/local", strings.NewReader(body)))
			if rec.Code != tc.status {
				t.Fatalf("HTTP %d, want %d: %s", rec.Code, tc.status, rec.Body.String())
			}
			models, err := st.ListModels()
			if err != nil {
				t.Fatal(err)
			}
			want := 0
			if tc.status == http.StatusCreated {
				want = 1
			}
			if len(models) != want {
				t.Fatalf("persisted %d models, want %d", len(models), want)
			}
		})
	}
}
