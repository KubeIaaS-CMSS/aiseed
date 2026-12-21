//go:build multiproc

package l2

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/installcred"
)

const fleetAdminPassword = "aiseed-test-password-2026"

// serverCommand builds a `aiseed serve` process whose first start creates
// the admin account with password, the way an installed server receives it:
// through <data>/initial-credentials, never the environment.
func serverCommand(t *testing.T, password, bin string, args ...string) *exec.Cmd {
	t.Helper()
	if err := auth.ValidatePassword(password); err != nil {
		t.Fatalf("invalid first-start admin fixture password: %v", err)
	}
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--data" {
			prepareVictoriaBinaries(t, args[i+1])
			if err := installcred.WriteInitialCredentials(args[i+1], "admin", password); err != nil {
				t.Fatalf("write initial credentials: %v", err)
			}
		}
	}
	args = fixtureObservationArgs(t, args)
	cmd := exec.Command(bin, append(args, "--log-level", "warn")...)
	cmd.Env = os.Environ()
	return cmd
}

// Each server owns real observability processes and data. Reuse the pinned
// executables without copying them into every temporary (sometimes tiny) disk.
func prepareVictoriaBinaries(t *testing.T, dataDir string) {
	t.Helper()
	dir := filepath.Join(dataDir, "victoria-bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, binary := range []struct{ kind, name string }{{"vm", "victoria-metrics"}, {"vl", "victoria-logs"}} {
		source := filepath.Join(repoRoot(), "victoria", binary.kind, binary.name+"-prod-"+runtime.GOARCH)
		if info, err := os.Stat(source); err != nil || info.Mode()&0o111 == 0 {
			t.Fatalf("missing executable %s; run make fetch-victoria: %v", source, err)
		}
		target := filepath.Join(dir, binary.name)
		if _, err := os.Stat(target); err == nil {
			continue
		}
		if err := os.Symlink(source, target); err != nil {
			t.Fatal(err)
		}
	}
}
