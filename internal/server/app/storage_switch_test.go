package app

import (
	"context"
	"errors"
	"slices"
	"testing"

	"aiseed.ai/aiseed/internal/server/api"
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/logsvl"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/server/tsdbvm"
)

// fakeVictoria stands in for the child processes and records what the storage
// settings asked of them, in order. It exists so the runtime switch (ADR 0087
// decision 5) can be observed without a VM/VL binary on the test host.
type fakeVictoria struct {
	endpoint string
	started  bool
	startErr error
	// calls is "ensure"/"stop"; the order is the contract under test.
	calls []string
	// onStop runs inside stop, before the call is recorded, so a test can
	// read the setting that must already be active.
	onStop func()
}

func (f *fakeVictoria) metricsEndpoint() string { return f.endpoint }
func (f *fakeVictoria) logsEndpoint() string    { return f.endpoint }

func (f *fakeVictoria) ensureMetricsLocal(context.Context) (string, bool, error) {
	return f.ensure()
}

func (f *fakeVictoria) ensureLogsLocal(context.Context) (string, bool, error) {
	return f.ensure()
}

func (f *fakeVictoria) ensure() (string, bool, error) {
	f.calls = append(f.calls, "ensure")
	if f.startErr != nil {
		return "", false, f.startErr
	}
	return f.endpoint, f.started, nil
}

func (f *fakeVictoria) stopMetrics(context.Context) error {
	f.stop()
	return nil
}

func (f *fakeVictoria) stopLogs(context.Context) error {
	f.stop()
	return nil
}

func (f *fakeVictoria) stop() {
	if f.onStop != nil {
		f.onStop()
	}
	f.calls = append(f.calls, "stop")
}

// A save of mode local starts the child, points the store at it, and keeps the
// external endpoint so a later switch back does not need it typed again.
func TestStorageSwitchToLocalStartsTheChild(t *testing.T) {
	st := telemetryTestStore(t)
	if err := st.SetMetricsForward(store.MetricsForward{
		Mode: store.StorageModeExternal, Endpoint: "http://vm.example.com",
	}); err != nil {
		t.Fatal(err)
	}
	victoria := &fakeVictoria{endpoint: "http://127.0.0.1:19428"}
	svc := newMetricsForward(Config{}, st, tsdbvm.New(tsdbvm.Options{}), victoria, nil)

	got, err := svc.UpdateForward(context.Background(), dto.MetricsForwardUpdate{Mode: ptr(store.StorageModeLocal)})
	if err != nil {
		t.Fatalf("switch to local: %v", err)
	}
	if got.Mode != store.StorageModeLocal || got.Status.ImportURL != "http://127.0.0.1:19428/api/v1/import" {
		t.Fatalf("forward after local switch = %+v", got)
	}
	if !slices.Equal(victoria.calls, []string{"ensure"}) {
		t.Fatalf("child calls = %v, want only ensure", victoria.calls)
	}
	stored, err := st.MetricsForward()
	if err != nil {
		t.Fatal(err)
	}
	if stored.Mode != store.StorageModeLocal || stored.Endpoint != "http://vm.example.com" {
		t.Fatalf("stored setting = %+v, want local with the external endpoint kept", stored)
	}
}

// A save of mode external takes effect first and only then stops the child:
// stopping it while writes still target it would spool the traffic that is
// about to be rerouted anyway.
func TestStorageSwitchToExternalStopsTheChildAfterTheSetting(t *testing.T) {
	st := telemetryTestStore(t)
	if err := st.SetMetricsForward(store.MetricsForward{Mode: store.StorageModeLocal}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetLogsStorage(store.LogsStorage{Mode: store.StorageModeLocal}); err != nil {
		t.Fatal(err)
	}
	var metricsModeAtStop, logsModeAtStop []string
	metricsChild := &fakeVictoria{endpoint: "http://127.0.0.1:19428"}
	metricsChild.onStop = func() {
		stored, err := st.MetricsForward()
		if err != nil {
			t.Error(err)
			return
		}
		metricsModeAtStop = append(metricsModeAtStop, stored.Mode+" "+stored.Endpoint)
	}
	logsChild := &fakeVictoria{endpoint: "http://127.0.0.1:19429"}
	logsChild.onStop = func() {
		stored, err := st.LogsStorage()
		if err != nil {
			t.Error(err)
			return
		}
		logsModeAtStop = append(logsModeAtStop, stored.Mode+" "+stored.Endpoint)
	}
	metrics := newMetricsForward(Config{}, st, tsdbvm.New(tsdbvm.Options{}), metricsChild, nil)
	logs := newLogsStorage(Config{}, st, logsvl.New(logsvl.Options{}), logsChild, nil)

	gotMetrics, err := metrics.UpdateForward(context.Background(), dto.MetricsForwardUpdate{
		Mode: ptr(store.StorageModeExternal), Endpoint: "http://vm2.example.com",
	})
	if err != nil {
		t.Fatalf("switch metrics to external: %v", err)
	}
	if gotMetrics.Mode != store.StorageModeExternal || gotMetrics.Status.ImportURL != "http://vm2.example.com/api/v1/import" {
		t.Fatalf("metrics forward = %+v", gotMetrics)
	}
	gotLogs, err := logs.UpdateForward(context.Background(), dto.LogsStorageUpdate{
		Mode: ptr(store.StorageModeExternal), Endpoint: "http://vl2.example.com",
	})
	if err != nil {
		t.Fatalf("switch logs to external: %v", err)
	}
	if gotLogs.Mode != store.StorageModeExternal || gotLogs.Status.InsertURL != "http://vl2.example.com/insert/jsonline" {
		t.Fatalf("logs storage = %+v", gotLogs)
	}
	if !slices.Equal(metricsChild.calls, []string{"stop"}) || !slices.Equal(logsChild.calls, []string{"stop"}) {
		t.Fatalf("child calls = metrics %v, logs %v, want one stop each", metricsChild.calls, logsChild.calls)
	}
	if !slices.Equal(metricsModeAtStop, []string{store.StorageModeExternal + " http://vm2.example.com"}) ||
		!slices.Equal(logsModeAtStop, []string{store.StorageModeExternal + " http://vl2.example.com"}) {
		t.Fatalf("settings seen while stopping = metrics %v, logs %v, want the external switch already saved", metricsModeAtStop, logsModeAtStop)
	}
}

// A local switch whose child cannot start keeps the saved setting and stops
// nothing: the child never came up, and the previous endpoint keeps serving.
func TestStorageSwitchToLocalFailureKeepsTheSetting(t *testing.T) {
	st := telemetryTestStore(t)
	if err := st.SetMetricsForward(store.MetricsForward{
		Mode: store.StorageModeExternal, Endpoint: "http://vm.example.com",
	}); err != nil {
		t.Fatal(err)
	}
	victoria := &fakeVictoria{startErr: errors.New("no bundled victoria-metrics binary found")}
	svc := newMetricsForward(Config{}, st, tsdbvm.New(tsdbvm.Options{}), victoria, nil)

	_, err := svc.UpdateForward(context.Background(), dto.MetricsForwardUpdate{Mode: ptr(store.StorageModeLocal)})
	var me *api.MetricsForwardError
	if !errors.As(err, &me) || me.Code != api.ErrorMetricsForwardLocalUnavailable {
		t.Fatalf("failed local switch = %v, want %s", err, api.ErrorMetricsForwardLocalUnavailable)
	}
	if !slices.Equal(victoria.calls, []string{"ensure"}) {
		t.Fatalf("child calls = %v, want only the failed ensure", victoria.calls)
	}
	stored, err := st.MetricsForward()
	if err != nil {
		t.Fatal(err)
	}
	if stored.Mode != store.StorageModeExternal || stored.Endpoint != "http://vm.example.com" {
		t.Fatalf("stored setting after a failed switch = %+v, want it unchanged", stored)
	}
}
