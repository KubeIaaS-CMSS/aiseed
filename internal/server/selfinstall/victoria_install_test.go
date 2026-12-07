package selfinstall

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// victoriaFixture writes a release archive's victoria/ tree (fake binaries
// for this arch plus the upstream LICENSE) into dir and returns it.
func victoriaFixture(t *testing.T, dir string) string {
	t.Helper()
	arch := runtime.GOARCH
	for _, member := range []struct{ kind, name string }{
		{"vm", "victoria-metrics-prod-" + arch},
		{"vl", "victoria-logs-prod-" + arch},
	} {
		path := filepath.Join(dir, "victoria", member.kind, member.name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte("fake "+member.name), 0o755); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	lic := filepath.Join(dir, "victoria", "LICENSE")
	if err := os.WriteFile(lic, []byte("Apache License"), 0o644); err != nil {
		t.Fatalf("write LICENSE: %v", err)
	}
	return dir
}

// An install run from an unpacked release archive finds victoria/ next to the
// running binary, not in the install directory, and lands the stripped names
// in the data dir's victoria-bin.
func TestInstallVictoriaBinariesFromSelfDirectory(t *testing.T) {
	source := victoriaFixture(t, t.TempDir())
	h := newHarness(t, filepath.Join(t.TempDir(), "opt", "aiseed", "server"))
	h.installer.WithSelf(filepath.Join(source, "aiseed"))

	if err := h.installer.installVictoriaBinaries(context.Background()); err != nil {
		t.Fatalf("installVictoriaBinaries: %v", err)
	}
	binDir := h.layout.VictoriaBinDir()
	for _, name := range []string{"victoria-metrics", "victoria-logs"} {
		got, err := os.ReadFile(filepath.Join(binDir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if len(got) == 0 {
			t.Fatalf("%s is empty", name)
		}
	}
	if lic, err := os.ReadFile(filepath.Join(binDir, "VICTORIA-LICENSE")); err != nil || string(lic) != "Apache License" {
		t.Fatalf("VICTORIA-LICENSE: err=%v content=%q", err, lic)
	}
}

// The install directory remains a valid source for flows that stage victoria/
// there, even though the running binary sits elsewhere.
func TestInstallVictoriaBinariesFromInstallDirectory(t *testing.T) {
	h := newHarness(t, t.TempDir())
	victoriaFixture(t, h.layout.Dir) // the fallback source
	h.installer.WithSelf(filepath.Join(t.TempDir(), "aiseed-source"))

	if err := h.installer.installVictoriaBinaries(context.Background()); err != nil {
		t.Fatalf("installVictoriaBinaries: %v", err)
	}
	if _, err := os.Stat(filepath.Join(h.layout.VictoriaBinDir(), "victoria-metrics")); err != nil {
		t.Fatalf("victoria-metrics not installed from the install directory: %v", err)
	}
}

// A dev build carries no victoria/ tree anywhere: the install is a no-op and
// the data dir stays without a victoria-bin.
func TestInstallVictoriaBinariesWithoutSourceIsNoop(t *testing.T) {
	h := newHarness(t, t.TempDir())
	h.installer.WithSelf(filepath.Join(t.TempDir(), "aiseed-source"))

	if err := h.installer.installVictoriaBinaries(context.Background()); err != nil {
		t.Fatalf("installVictoriaBinaries: %v", err)
	}
	if _, err := os.Stat(h.layout.VictoriaBinDir()); !os.IsNotExist(err) {
		t.Fatalf("victoria-bin should not exist, stat err=%v", err)
	}
}

// A full install run from an unpacked release archive — the operator unpacks
// aiseed-<version>-linux-<arch>.tar.gz somewhere and runs ./aiseed install —
// lands the bundled VM/VL binaries in the data dir. The source victoria/ tree
// sits next to the binary that ran, not in the install directory; an install
// that only looked there would silently skip the binaries and the new server
// would refuse to start.
func TestInstallLandsVictoriaBinariesFromTheArchiveLayout(t *testing.T) {
	h := newHarness(t, t.TempDir())
	self := h.installSelf("aiseed binary v1")
	victoriaFixture(t, filepath.Dir(self))
	req := h.quiet()
	req.ServiceUser = DefaultServiceUser
	req.Password = "fresh-install-password-2026"

	h.mustInstall(req)

	binDir := h.layout.VictoriaBinDir()
	for name, want := range map[string]string{
		"victoria-metrics": "fake victoria-metrics-prod-" + runtime.GOARCH,
		"victoria-logs":    "fake victoria-logs-prod-" + runtime.GOARCH,
		"VICTORIA-LICENSE": "Apache License",
	} {
		if got := readFile(t, filepath.Join(binDir, name)); got != want {
			t.Fatalf("%s = %q, want %q", name, got, want)
		}
	}
}
