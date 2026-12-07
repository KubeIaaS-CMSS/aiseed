package selfinstall

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// victoriaMembers builds a release archive's victoria/ member set for this
// host's architecture, with distinct content per file so tests can tell what
// landed where.
func victoriaMembers(vm, vl, lic string) map[string]string {
	arch := runtime.GOARCH
	return map[string]string{
		binaryName: "new binary",
		"victoria/vm/victoria-metrics-prod-" + arch: vm,
		"victoria/vl/victoria-logs-prod-" + arch:    vl,
		"victoria/LICENSE":                          lic,
		"victoria/vm/victoria-metrics-prod-notmine": "another arch",
	}
}

// writeOldVictoria puts VM/VL binaries from a previous release into the data
// directory, as an installation upgraded from ADR 0087 onwards has.
func (h *harness) writeOldVictoria() {
	h.t.Helper()
	binDir := h.layout.VictoriaBinDir()
	writeFile(h.t, filepath.Join(binDir, "victoria-metrics"), "old vm", 0o755)
	writeFile(h.t, filepath.Join(binDir, "victoria-logs"), "old vl", 0o755)
	writeFile(h.t, filepath.Join(binDir, "VICTORIA-LICENSE"), "old license", 0o644)
}

// An upgrade installs the release's bundled VM/VL binaries alongside the
// binary it replaces, and the snapshot it takes first holds the previous
// ones — that is what makes a rollback put the whole release back.
func TestUpgradeInstallsTheBundledVictoriaBinaries(t *testing.T) {
	h := newHarness(t, t.TempDir())
	h.writeExistingInstall("v1.0.0")
	h.writeOldVictoria()
	h.useSiteArchive("v2.0.0", victoriaMembers("new vm", "new vl", "new license"))

	report, err := h.installer.Upgrade(context.Background(), h.upgradeReq())
	if err != nil {
		t.Fatalf("upgrade: %v (stderr: %s)", err, h.errOut.String())
	}
	binDir := h.layout.VictoriaBinDir()
	if got := readFile(t, filepath.Join(binDir, "victoria-metrics")); got != "new vm" {
		t.Fatalf("victoria-metrics = %q", got)
	}
	if got := readFile(t, filepath.Join(binDir, "victoria-logs")); got != "new vl" {
		t.Fatalf("victoria-logs = %q", got)
	}
	if got := readFile(t, filepath.Join(binDir, "VICTORIA-LICENSE")); got != "new license" {
		t.Fatalf("VICTORIA-LICENSE = %q", got)
	}

	members := readArchive(t, report.Backup)
	if got := members["bin/victoria/victoria-metrics"]; got != "old vm" {
		t.Fatalf("backup victoria-metrics = %q", got)
	}
	if got := members["bin/victoria/victoria-logs"]; got != "old vl" {
		t.Fatalf("backup victoria-logs = %q", got)
	}
	if got := members["bin/victoria/VICTORIA-LICENSE"]; got != "old license" {
		t.Fatalf("backup VICTORIA-LICENSE = %q", got)
	}
}

// A release without a bundled victoria/ tree — a dev build, an older package —
// leaves the installed VM/VL binaries alone instead of removing them.
func TestUpgradeKeepsVictoriaBinariesWithoutATree(t *testing.T) {
	h := newHarness(t, t.TempDir())
	h.writeExistingInstall("v1.0.0")
	h.writeOldVictoria()
	h.useSite("v2.0.0", []byte("new binary"))

	if _, err := h.installer.Upgrade(context.Background(), h.upgradeReq()); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if got := readFile(t, filepath.Join(h.layout.VictoriaBinDir(), "victoria-metrics")); got != "old vm" {
		t.Fatalf("victoria-metrics = %q, want it untouched", got)
	}
	if got := readFile(t, filepath.Join(h.layout.VictoriaBinDir(), "victoria-logs")); got != "old vl" {
		t.Fatalf("victoria-logs = %q, want it untouched", got)
	}
}

// When the new version never answers, the rollback restores the previous
// VM/VL binaries together with the binary, database and configuration — a
// rolled-back upgrade leaves no new victoria binary behind reading old data.
func TestUpgradeRollbackRestoresVictoriaBinaries(t *testing.T) {
	h := newHarness(t, t.TempDir())
	h.writeExistingInstall("v1.0.0")
	h.writeOldVictoria()
	h.useSiteArchive("v2.0.0", victoriaMembers("new vm", "new vl", "new license"))
	// The replacement starts and then fails its readiness probe.
	h.deps.Health = func(context.Context, string) (string, error) { return "", errors.New("connection refused") }
	h.installer = New(h.layout, h.deps, h.io)

	report, err := h.installer.Upgrade(context.Background(), h.upgradeReq())
	if err == nil {
		t.Fatal("upgrade reported success although the new version never answered")
	}
	if !report.RolledBack {
		t.Fatalf("report = %+v", report)
	}
	binDir := h.layout.VictoriaBinDir()
	if got := readFile(t, filepath.Join(binDir, "victoria-metrics")); got != "old vm" {
		t.Fatalf("the previous victoria-metrics was not restored: %q", got)
	}
	if got := readFile(t, filepath.Join(binDir, "victoria-logs")); got != "old vl" {
		t.Fatalf("the previous victoria-logs was not restored: %q", got)
	}
	if got := readFile(t, filepath.Join(binDir, "VICTORIA-LICENSE")); got != "old license" {
		t.Fatalf("the previous VICTORIA-LICENSE was not restored: %q", got)
	}
}

// An installation without bundled VM/VL binaries (an external endpoint, an
// older package) upgrades cleanly: a release without a victoria/ tree does
// not create a victoria-bin out of nothing.
func TestUpgradeWithoutVictoriaBinariesStaysWithoutThem(t *testing.T) {
	h := newHarness(t, t.TempDir())
	h.writeExistingInstall("v1.0.0")
	h.useSite("v2.0.0", []byte("new binary"))

	if _, err := h.installer.Upgrade(context.Background(), h.upgradeReq()); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if _, err := os.Stat(filepath.Join(h.layout.VictoriaBinDir(), "victoria-metrics")); !os.IsNotExist(err) {
		t.Fatalf("victoria-metrics should not exist, stat err=%v", err)
	}
}
