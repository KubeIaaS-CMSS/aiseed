package app

import (
	"errors"
	"testing"

	"aiseed.ai/aiseed/internal/server/api"
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/logsvl"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/server/tsdbvm"
)

func TestStorageModePrecedence(t *testing.T) {
	type row struct {
		mode     string
		endpoint string
	}
	tests := []struct {
		name   string
		row    row
		config string
		mode   endpointMode
	}{
		{name: "explicit local overrides server.yaml", row: row{mode: store.StorageModeLocal}, config: "http://config-vm", mode: endpointModeLocal},
		{name: "explicit external wins", row: row{mode: store.StorageModeExternal, endpoint: "http://stored-vm"}, config: "http://config-vm", mode: endpointModeStored},
		{name: "legacy endpoint wins", row: row{endpoint: "http://legacy-vm"}, config: "http://config-vm", mode: endpointModeStored},
		{name: "server.yaml is inherited", config: "http://config-vm", mode: endpointModeConfig},
		{name: "empty is bundled", mode: endpointModeLocal},
		{name: "corrupt explicit external fails", row: row{mode: store.StorageModeExternal}, config: "http://config-vm", mode: endpointModeUnset},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := telemetryTestStore(t)
			if tt.row.mode != "" || tt.row.endpoint != "" {
				if err := st.SetMetricsForward(store.MetricsForward{Mode: tt.row.mode, Endpoint: tt.row.endpoint}); err != nil {
					t.Fatal(err)
				}
			}
			cfg := Config{MetricsVictoriaMetricsURL: tt.config}
			if _, _, mode := resolveMetricsEndpointMode(&cfg, st); mode != tt.mode {
				t.Fatalf("metrics mode = %v, want %v", mode, tt.mode)
			}

			st2 := telemetryTestStore(t)
			if tt.row.mode != "" || tt.row.endpoint != "" {
				if err := st2.SetLogsStorage(store.LogsStorage{Mode: tt.row.mode, Endpoint: tt.row.endpoint}); err != nil {
					t.Fatal(err)
				}
			}
			cfg2 := Config{LogsVictoriaLogsURL: tt.config}
			if _, _, mode := resolveLogsEndpointMode(&cfg2, st2); mode != tt.mode {
				t.Fatalf("logs mode = %v, want %v", mode, tt.mode)
			}
		})
	}
}

func TestStorageModeDraftsPreserveSwitchBackSettings(t *testing.T) {
	st := telemetryTestStore(t)
	if err := st.SetMetricsForward(store.MetricsForward{
		Mode:     store.StorageModeExternal,
		Endpoint: "http://vm.example.com",
		Headers:  []store.TelemetryHeader{{Name: "Authorization", Value: "Bearer metrics"}},
	}); err != nil {
		t.Fatal(err)
	}
	svc := newMetricsForward(Config{}, st, nil, &victoriaManager{}, nil)
	got, err := svc.draft(dto.MetricsForwardUpdate{Mode: ptr(store.StorageModeLocal)})
	if err != nil || got.Mode != store.StorageModeLocal || got.Endpoint != "http://vm.example.com" ||
		len(got.Headers) != 1 || got.Headers[0].Value != "Bearer metrics" {
		t.Fatalf("local draft = %+v, %v", got, err)
	}
	got, err = svc.draft(dto.MetricsForwardUpdate{Mode: ptr(store.StorageModeExternal), Endpoint: "http://other-vm.example.com"})
	if err != nil || got.Mode != store.StorageModeExternal || got.Endpoint != "http://other-vm.example.com" || len(got.Headers) != 0 {
		t.Fatalf("external draft = %+v, %v", got, err)
	}
	_, err = svc.draft(dto.MetricsForwardUpdate{Mode: ptr("config"), Endpoint: "http://vm.example.com"})
	var me *api.MetricsForwardError
	if !errors.As(err, &me) || me.Code != api.ErrorMetricsForwardModeInvalid {
		t.Fatalf("invalid metrics mode = %v", err)
	}
	// Omitting mode preserves the old endpoint-only API contract: the
	// update is explicit external, not a silent switch to local.
	got, err = svc.draft(dto.MetricsForwardUpdate{Endpoint: "http://third-vm.example.com"})
	if err != nil || got.Mode != store.StorageModeExternal {
		t.Fatalf("legacy draft = %+v, %v", got, err)
	}

	st2 := telemetryTestStore(t)
	if err := st2.SetLogsStorage(store.LogsStorage{
		Mode:     store.StorageModeExternal,
		Endpoint: "http://vl.example.com",
		Headers:  []store.TelemetryHeader{{Name: "Authorization", Value: "Bearer logs"}},
	}); err != nil {
		t.Fatal(err)
	}
	logs := newLogsStorage(Config{}, st2, nil, &victoriaManager{}, nil)
	gotLogs, err := logs.draft(dto.LogsStorageUpdate{Mode: ptr(store.StorageModeLocal)})
	if err != nil || gotLogs.Mode != store.StorageModeLocal || gotLogs.Endpoint != "http://vl.example.com" ||
		len(gotLogs.Headers) != 1 || gotLogs.Headers[0].Value != "Bearer logs" {
		t.Fatalf("local logs draft = %+v, %v", gotLogs, err)
	}
	_, err = logs.draft(dto.LogsStorageUpdate{Mode: ptr("config"), Endpoint: "http://vl.example.com"})
	var le *api.LogsStorageError
	if !errors.As(err, &le) || le.Code != api.ErrorLogsStorageModeInvalid {
		t.Fatalf("invalid logs mode = %v", err)
	}
}

func TestStorageModeForwardReportsTheInheritedConfigEndpoint(t *testing.T) {
	st := telemetryTestStore(t)
	metrics := newMetricsForward(
		Config{MetricsVictoriaMetricsURL: "http://config-vm:8428"},
		st,
		tsdbvm.New(tsdbvm.Options{}),
		&victoriaManager{},
		nil,
	)
	got := metrics.Forward()
	if got.Mode != storageModeConfig || got.Endpoint != "http://config-vm:8428" ||
		got.Status.ImportURL != "http://config-vm:8428/api/v1/import" {
		t.Fatalf("metrics forward = %+v", got)
	}

	logs := newLogsStorage(
		Config{LogsVictoriaLogsURL: "http://config-vl:9428"},
		telemetryTestStore(t),
		logsvl.New(logsvl.Options{}),
		&victoriaManager{},
		nil,
	)
	gotLogs := logs.Forward()
	if gotLogs.Mode != storageModeConfig || gotLogs.Endpoint != "http://config-vl:9428" ||
		gotLogs.Status.InsertURL != "http://config-vl:9428/insert/jsonline" {
		t.Fatalf("logs storage = %+v", gotLogs)
	}
}
