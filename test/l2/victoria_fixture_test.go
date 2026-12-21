//go:build multiproc

package l2

import (
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func fixtureConfigFromArgs(t *testing.T, args []string) (string, map[string]any) {
	t.Helper()
	for i := 0; i+1 < len(args); i++ {
		if args[i] != "--config" {
			continue
		}
		raw, err := os.ReadFile(args[i+1])
		if err != nil {
			t.Fatal(err)
		}
		var cfg map[string]any
		if err := yaml.Unmarshal(raw, &cfg); err != nil {
			t.Fatal(err)
		}
		return args[i+1], cfg
	}
	t.Fatal("server command has no observation-store configuration")
	return "", nil
}

func TestServerCommandKeepsVictoriaStoresAcrossRestart(t *testing.T) {
	data := t.TempDir()
	first := serverCommand(t, fleetAdminPassword, "unused", "serve", "--data", data)
	path, cfg := fixtureConfigFromArgs(t, first.Args)
	metrics, mok := cfg["metrics_victoriametrics_url"].(string)
	logs, lok := cfg["logs_victorialogs_url"].(string)
	if !mok || !lok || metrics == "" || logs == "" {
		t.Fatalf("missing external stores: %+v", cfg)
	}
	resp, err := http.Post(logs+"/insert/jsonline", "application/json", strings.NewReader(`{"_time":"2026-12-14T01:00:00Z","_msg":"before restart"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("insert = %d", resp.StatusCode)
	}
	second := serverCommand(t, fleetAdminPassword, "unused", "serve", "--data", data)
	path2, cfg2 := fixtureConfigFromArgs(t, second.Args)
	if path2 != path || cfg2["metrics_victoriametrics_url"] != metrics || cfg2["logs_victorialogs_url"] != logs {
		t.Fatalf("restart replaced site stores: %s %+v -> %s %+v", path, cfg, path2, cfg2)
	}
	query := url.Values{"query": {"*"}, "start": {"2026-12-14T00:00:00Z"}, "end": {"2026-12-15T00:00:00Z"}}
	resp, err = http.Get(logs + "/select/logsql/query?" + query.Encode())
	if err != nil {
		t.Fatal(err)
	}
	rows, readErr := io.ReadAll(resp.Body)
	resp.Body.Close()
	if readErr != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(rows), "before restart") {
		t.Fatalf("restart lost stored logs: status=%d body=%s err=%v", resp.StatusCode, rows, readErr)
	}
	other := serverCommand(t, fleetAdminPassword, "unused", "serve", "--data", t.TempDir())
	_, otherCfg := fixtureConfigFromArgs(t, other.Args)
	if otherCfg["metrics_victoriametrics_url"] == metrics || otherCfg["logs_victorialogs_url"] == logs {
		t.Fatal("different sites share observation stores")
	}
}

func TestServerCommandMergesSourceWithoutReplacingExistingStores(t *testing.T) {
	source := filepath.Join(t.TempDir(), "source.yaml")
	if err := os.WriteFile(source, []byte("extensions:\n  fixture: {unknown: kept}\nstorage_probe_roots: [/mnt]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	args := []string{"serve", "--data", data, "--config", source}
	first := serverCommand(t, fleetAdminPassword, "unused", args...)
	path, cfg := fixtureConfigFromArgs(t, first.Args)
	second := serverCommand(t, fleetAdminPassword, "unused", args...)
	path2, cfg2 := fixtureConfigFromArgs(t, second.Args)
	if path == source || path2 != path || cfg2["metrics_victoriametrics_url"] != cfg["metrics_victoriametrics_url"] || cfg2["logs_victorialogs_url"] != cfg["logs_victorialogs_url"] {
		t.Fatalf("source merge replaced stores or source path: %s %+v -> %s %+v", path, cfg, path2, cfg2)
	}
	want, _ := yaml.Marshal(cfg)
	got, _ := yaml.Marshal(cfg2)
	if string(got) != string(want) {
		t.Fatalf("source fields lost on restart: %s -> %s", want, got)
	}
}

func TestServerCommandPreservesExplicitConfiguration(t *testing.T) {
	source := filepath.Join(t.TempDir(), "original.yaml")
	raw := "outbound_allow_private_hosts: [127.0.0.1]\nstorage_probe_roots: [/mnt/models]\nextensions:\n  fixture:\n    unknown_field: [keep, me]\nmetrics_victoriametrics_url: https://metrics.example\nmetrics_victoriametrics_headers:\n  Authorization: fixture-token\nvictorialogs_port: 19499\n"
	if err := os.WriteFile(source, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := serverCommand(t, fleetAdminPassword, "unused", "serve", "--data", t.TempDir(), "--config", source)
	_, cfg := fixtureConfigFromArgs(t, cmd.Args)
	if cfg["metrics_victoriametrics_url"] != "https://metrics.example" || cfg["logs_victorialogs_url"] != nil || cfg["victorialogs_port"] != 19499 {
		t.Fatalf("explicit external/local configuration changed: %+v", cfg)
	}
	var want map[string]any
	if err := yaml.Unmarshal([]byte(raw), &want); err != nil {
		t.Fatal(err)
	}
	wantRaw, _ := yaml.Marshal(want)
	gotRaw, _ := yaml.Marshal(cfg)
	if string(gotRaw) != string(wantRaw) {
		t.Fatalf("source fields changed:\n%s\nwant:\n%s", gotRaw, wantRaw)
	}
	if got, err := os.ReadFile(source); err != nil || string(got) != raw {
		t.Fatalf("input configuration mutated: %v", err)
	}
}
