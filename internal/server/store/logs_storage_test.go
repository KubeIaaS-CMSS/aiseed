package store

import (
	"reflect"
	"strings"
	"testing"
)

// The log storage setting round-trips with header values encrypted at rest,
// and no row is the zero setting (the deployment default applies, ADR 0086).
func TestLogsStorageRoundTripsWithEncryptedHeaders(t *testing.T) {
	st := telemetryStore(t)
	if got, err := st.LogsStorage(); err != nil || !reflect.DeepEqual(got, LogsStorage{}) {
		t.Fatalf("no row = %+v, %v", got, err)
	}
	want := LogsStorage{
		Mode:     StorageModeExternal,
		Endpoint: "https://vlogs.example.com",
		Headers:  []TelemetryHeader{{Name: "Authorization", Value: "Bearer s3cret-token"}, {Name: "X-Scope-OrgID", Value: "lab"}},
	}
	if err := st.SetLogsStorage(want); err != nil {
		t.Fatal(err)
	}
	raw := st.GetSetting(SettingLogsStorage)
	if strings.Contains(raw, "s3cret-token") || strings.Contains(raw, `"lab"`) ||
		!strings.Contains(raw, `"name":"Authorization"`) || !strings.Contains(raw, `"value_cipher":"`) {
		t.Fatalf("row = %s", raw)
	}
	got, err := st.LogsStorage()
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("read back %+v, %v", got, err)
	}
	if !strings.Contains(raw, `"mode":"external"`) {
		t.Fatalf("mode was not persisted: %s", raw)
	}
	// A row written before ADR 0087 has no mode; empty means legacy and
	// callers infer it from the endpoint.
	if err := st.SetSetting(SettingLogsStorage, `{"endpoint":"https://legacy.example.com"}`); err != nil {
		t.Fatal(err)
	}
	got, err = st.LogsStorage()
	if err != nil || got.Mode != "" || got.Endpoint != "https://legacy.example.com" {
		t.Fatalf("legacy row = %+v, %v", got, err)
	}
	// Replacing the setting with no headers drops the old ones.
	if err := st.SetLogsStorage(LogsStorage{Endpoint: "x"}); err != nil {
		t.Fatal(err)
	}
	got, err = st.LogsStorage()
	if err != nil || !reflect.DeepEqual(got, LogsStorage{Endpoint: "x"}) {
		t.Fatalf("cleared = %+v, %v", got, err)
	}
}
