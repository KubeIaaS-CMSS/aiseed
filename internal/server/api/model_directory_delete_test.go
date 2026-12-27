package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestRegisteredDirectoryDeletionRechecksEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, inspection string
		inspectErr       error
		status           int
		remove           bool
	}{
		{"complete", `{"directory":{"has_payload":true},"metadata":{"entries":[{"path":".","format":"transformers"}]}}`, nil, 200, true},
		{"changed to parent directory", `{"directory":{"has_payload":true},"metadata":{"entries":[{"path":"a"},{"path":"b"}]}}`, nil, 200, false},
		{"unfinished", `{"directory":{"has_payload":true,"unfinished_download":"weights.part"},"metadata":{"entries":[{"path":"."}]}}`, nil, 200, false},
		{"unreadable evidence", `{"directory":{"has_payload":true},"metadata":{"read_error":true,"entries":[{"path":"."}]}}`, nil, 409, false},
		{"old agent", `{"metadata":{"entries":[{"path":"."}]}}`, nil, 409, false},
		{"unreadable", ``, errors.New("permission denied"), 409, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, st := registerPathRig(t, "delete_directory_"+strings.ReplaceAll(tc.name, " ", "_"), func(map[string]any) string { return "{}" })
			node, err := st.NodeByUUID("node-1")
			if err != nil {
				t.Fatal(err)
			}
			m, err := st.UpsertModel(&store.Model{TenantID: 1, Source: "local", SourceID: "example", Name: "example"})
			if err != nil {
				t.Fatal(err)
			}
			ref := store.FileRef{ModelID: m.ID, NodeID: node.ID, StorageID: st.DefaultLocalStorageID()}
			if _, err := st.RegisterModelFile(ref, "/models/example", 7); err != nil {
				t.Fatal(err)
			}
			var inspected, removed int
			h.d.CallNode = func(_ context.Context, uuid, method string, params any) (json.RawMessage, error) {
				if uuid != node.UUID {
					t.Fatalf("wrong node %s", uuid)
				}
				switch method {
				case proto.RPCRegisterPath:
					inspected++
					return json.RawMessage(tc.inspection), tc.inspectErr
				case proto.RPCStorageDirectoryRemove:
					removed++
					return directoryRemovalAck(t, params, false), nil
				default:
					t.Fatalf("unexpected RPC %s", method)
					return nil, nil
				}
			}
			req := tenantHTTPRequest(http.MethodDelete, "/", nil)
			req = req.WithContext(chiRouteContext(req.Context(), map[string]string{"id": fmt.Sprint(m.ID), "uuid": node.UUID}))
			rec := httptest.NewRecorder()
			h.evictModelNode(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("HTTP=%d, want %d: %s", rec.Code, tc.status, rec.Body.String())
			}
			if inspected != 1 || (removed == 1) != tc.remove || removed > 1 {
				t.Fatalf("inspections=%d removals=%d", inspected, removed)
			}
			if tc.status == 200 {
				if _, err := st.ModelFileAt(ref); !errors.Is(err, store.ErrNotFound) {
					t.Fatalf("registration retained: %v", err)
				}
				if !tc.remove && !strings.Contains(rec.Body.String(), `"files_retained":true`) {
					t.Fatalf("missing retained-files notice: %s", rec.Body.String())
				}
			} else if _, err := st.ModelFileAt(ref); err != nil {
				t.Fatalf("unknown evidence lost registration: %v", err)
			}
		})
	}
}
