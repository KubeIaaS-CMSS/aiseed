package cli

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func runSupportBundle(t *testing.T, args ...string) (int, string) {
	t.Helper()
	// The command's failure is reported through the logger.
	var stderr bytes.Buffer
	code := Run(slog.New(slog.NewTextHandler(&stderr, nil)), append([]string{"support-bundle"}, args...), &stderr, Options{})
	return code, stderr.String()
}

// A window whose dates cannot be read is refused before the command reads
// anything: the operator is told which flag was wrong.
func TestSupportBundleRefusesAWindowItCannotRead(t *testing.T) {
	code, stderr := runSupportBundle(t, "--data", t.TempDir(), "--from", "yesterday", "--to", "2026-11-02T12:00:00Z")
	if code == 0 || !strings.Contains(stderr, "--from") {
		t.Fatalf("exit %d:\n%s", code, stderr)
	}
}
