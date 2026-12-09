package store

import (
	"reflect"
	"strings"
	"testing"
)

func TestMetricsForwardRoundTripsWithExplicitMode(t *testing.T) {
	st := telemetryStore(t)
	if got, err := st.MetricsForward(); err != nil || !reflect.DeepEqual(got, MetricsForward{}) {
		t.Fatalf("no row = %+v, %v", got, err)
	}
	want := MetricsForward{
		Mode:     StorageModeLocal,
		Endpoint: "https://vm.example.com",
		Headers:  []TelemetryHeader{{Name: "Authorization", Value: "Bearer s3cret-token"}},
	}
	if err := st.SetMetricsForward(want); err != nil {
		t.Fatal(err)
	}
	raw := st.GetSetting(SettingMetricsForward)
	if strings.Contains(raw, "s3cret-token") || !strings.Contains(raw, `"mode":"local"`) ||
		!strings.Contains(raw, `"value_cipher":"`) {
		t.Fatalf("row = %s", raw)
	}
	got, err := st.MetricsForward()
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("read back %+v, %v", got, err)
	}

	// A row written before ADR 0087 has no mode; empty means legacy and
	// callers infer it from the endpoint.
	if err := st.SetSetting(SettingMetricsForward, `{"endpoint":"https://legacy.example.com"}`); err != nil {
		t.Fatal(err)
	}
	got, err = st.MetricsForward()
	if err != nil || got.Mode != "" || got.Endpoint != "https://legacy.example.com" {
		t.Fatalf("legacy row = %+v, %v", got, err)
	}
}
