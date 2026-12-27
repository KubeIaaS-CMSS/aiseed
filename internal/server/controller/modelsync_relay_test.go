package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/netplan"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestModelSyncRelayPermissionAndTransportEvidence(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "allowed", true: "direct only"}[disabled], func(t *testing.T) {
			st, model, source, target, _ := setupModelSyncController(t)
			if disabled {
				lan, err := st.CreateNetwork(&store.Network{Name: "direct-storage", Type: netplan.TypeHostEthernet, CIDR: "10.0.0.0/24", Roles: store.EncodeStringList([]string{netplan.RoleStorageSync})})
				if err != nil {
					t.Fatal(err)
				}
				for _, node := range []*store.Node{source, target} {
					if _, err := st.CreateNetworkAttachment(&store.NetworkAttachment{NetworkID: lan.ID, NodeID: node.ID}); err != nil {
						t.Fatal(err)
					}
				}
				if err := st.SetNodeManagementRolesOff(target.UUID, []string{netplan.RoleStorageSync}); err != nil {
					t.Fatal(err)
				}
				target.ManagementRolesOff = `["storage_sync"]`
			}
			const transfer = "relay-evidence"
			if err := st.BeginModelSync(store.FileRef{ModelID: model.ID, NodeID: target.ID}, source.ID, transfer, 12); err != nil {
				t.Fatal(err)
			}
			mf, _ := st.ModelFileByModelNode(model.ID, target.ID)
			var logs bytes.Buffer
			transport := "relay"
			if disabled {
				transport = "direct"
			}
			hub := &modelSyncHub{online: map[string]bool{source.UUID: true, target.UUID: true}, copyResult: &proto.ModelSyncCopyResult{TransferID: transfer, Transport: transport}}
			c := New(st, hub, slog.New(slog.NewJSONHandler(&logs, nil)))
			key := store.ModelFileKey(mf.ID)
			run := &modelSyncRun{tenantID: model.TenantID, transferID: transfer, cancel: func() {}}
			c.syncs.register(key, run)
			c.runModelSync(context.Background(), key, run, peerSource{node: source, path: "/models/Qwen3", sizeBytes: 12}, target, mf, netplan.StoragePath{})
			c.clearModelSync(key, run)
			if len(hub.requests) != 1 || hub.requests[0].AllowRelay == disabled {
				t.Fatalf("requests=%+v disabled=%v", hub.requests, disabled)
			}
			var record map[string]any
			for _, line := range strings.Split(logs.String(), "\n") {
				var item map[string]any
				if json.Unmarshal([]byte(line), &item) == nil && item["msg"] == "peer model sync peer-confirmed" {
					record = item
				}
			}
			if record["transport"] != transport {
				t.Fatalf("transport evidence missing: %s", logs.String())
			}
		})
	}
}
