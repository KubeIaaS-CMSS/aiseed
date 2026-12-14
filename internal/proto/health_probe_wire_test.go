package proto

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestResolvedLaunchHealthProbeWireAndLegacyDefault(t *testing.T) {
	var spec ResolvedLaunch
	if err := json.Unmarshal([]byte(`{"health_probe":"responds"}`), &spec); err != nil {
		t.Fatal(err)
	}
	if spec.HealthProbe != HealthProbeResponds {
		t.Fatalf("probe = %q", spec.HealthProbe)
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil || string(keys["health_probe"]) != `"responds"` {
		t.Fatalf("wire = %s, %v", raw, err)
	}
	var roundTrip ResolvedLaunch
	if err := json.Unmarshal(raw, &roundTrip); err != nil || roundTrip.HealthProbe != spec.HealthProbe {
		t.Fatalf("round trip = %+v, %v", roundTrip, err)
	}
	// Decoding a legacy launch into a fresh value retains the strict 200 probe.
	var legacy ResolvedLaunch
	if err := json.Unmarshal([]byte(`{}`), &legacy); err != nil {
		t.Fatal(err)
	}
	legacyRaw, err := json.Marshal(legacy)
	if err != nil || strings.Contains(string(legacyRaw), "health_probe") || HealthAnswerReady(legacy.HealthProbe, 204) {
		t.Fatalf("legacy = %s, %v", legacyRaw, err)
	}
}
