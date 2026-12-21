//go:build multiproc

package l2

import (
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"

	"aiseed.ai/aiseed/internal/testenv"
)

// fixtureObservationConfig belongs to one site's test lifetime, not one server
// process. Its stable file keeps the same HTTP stores across abrupt restarts.
// Only deployment defaults are supplied: saved database modes still override
// these values, including an explicit local mode with no available bundle.
func fixtureObservationConfig(t *testing.T, target, source string) string {
	t.Helper()
	previous := readFixtureYAML(t, target, true)
	if source == "" && previous != nil {
		return target
	}
	doc := readFixtureYAML(t, source, false)
	if doc == nil {
		doc = &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	root := doc.Content[0]
	metricsKey, logsKey := "metrics_victoriametrics_url", "logs_victorialogs_url"
	needMetrics := fixtureYAMLValue(root, metricsKey) == nil && fixtureYAMLValue(root, "victoriametrics_port") == nil
	needLogs := fixtureYAMLValue(root, logsKey) == nil && fixtureYAMLValue(root, "victorialogs_port") == nil
	if previous != nil {
		for _, key := range []string{metricsKey, logsKey} {
			if (key == metricsKey && needMetrics) || (key == logsKey && needLogs) {
				if saved := fixtureYAMLValue(previous.Content[0], key); saved != nil {
					appendFixtureYAML(root, key, saved)
				}
			}
		}
	}
	needMetrics = needMetrics && fixtureYAMLValue(root, metricsKey) == nil
	needLogs = needLogs && fixtureYAMLValue(root, logsKey) == nil
	if needMetrics || needLogs {
		metrics, logs := testenv.StartVictoriaStores(t)
		if needMetrics {
			appendFixtureYAML(root, metricsKey, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: metrics})
		}
		if needLogs {
			appendFixtureYAML(root, logsKey, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: logs})
		}
	}
	raw, err := yaml.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, raw, 0o600); err != nil {
		t.Fatalf("write site observation configuration: %v", err)
	}
	return target
}

func readFixtureYAML(t *testing.T, path string, missingOK bool) *yaml.Node {
	t.Helper()
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if missingOK && os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		t.Fatalf("fixture configuration is not a YAML mapping: %s", path)
	}
	return &doc
}

func fixtureYAMLValue(root *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == key {
			return root.Content[i+1]
		}
	}
	return nil
}

func appendFixtureYAML(root *yaml.Node, key string, value *yaml.Node) {
	root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, value)
}

func fixtureObservationArgs(t *testing.T, args []string) []string {
	t.Helper()
	args = append([]string(nil), args...)
	data, source, configIndex := "", "", -1
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--data":
			data = args[i+1]
		case "--config":
			source, configIndex = args[i+1], i+1
		}
	}
	if data == "" {
		t.Fatal("server fixture requires an explicit data directory")
	}
	path := fixtureObservationConfig(t, filepath.Join(data, "l2-server.yaml"), source)
	if configIndex >= 0 {
		args[configIndex] = path
		return args
	}
	return append(args, "--config", path)
}
