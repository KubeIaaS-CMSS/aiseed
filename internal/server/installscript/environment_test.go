package installscript

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScriptRunsRecordedConfigurationWithoutInheritedOverrides(t *testing.T) {
	h := newLinuxHost(t)
	captured := filepath.Join(t.TempDir(), "launch-environment")
	stub := strings.TrimSuffix(linuxAgentStub, "exit 0\n") + `if [ "$1" = run ]; then
  printf '%s\n' "${AISEED_SERVER-unset}" "${AISEED_TOKEN-unset}" "${AISEED_CONNECT_MODE-unset}" "${AISEED_SERVER_DIAL_LISTEN-unset}" "${AISEED_RUNTIME_DRIVER-unset}" "${AISEED_RUNTIME_MOUNT_ROOT-unset}" "${AISEED_UDOCKER_BUNDLE-unset}" "${AISEED_TEST_KEEP-unset}" > "$CAPTURED"
fi
exit 0
`
	if err := os.WriteFile(h.uploaded, []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	stale := []string{
		"CAPTURED=" + captured, "AISEED_TEST_KEEP=kept",
		"AISEED_SERVER=http://old.example", "AISEED_TOKEN=old-token",
		"AISEED_CONNECT_MODE=agent_dial", "AISEED_SERVER_DIAL_LISTEN=127.0.0.1:1",
		"AISEED_RUNTIME_DRIVER=udocker", "AISEED_RUNTIME_MOUNT_ROOT=/old-mounts",
		"AISEED_UDOCKER_BUNDLE=/old-bundle",
	}
	assertEnvironment := func() {
		t.Helper()
		deadline := time.NewTimer(3 * time.Second)
		defer deadline.Stop()
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			data, _ := os.ReadFile(captured)
			if strings.Count(string(data), "\n") == 8 {
				want := strings.Repeat("unset\n", 7) + "kept\n"
				if string(data) != want {
					t.Fatalf("agent inherited stale launch overrides: %q", data)
				}
				return
			}
			select {
			case <-deadline.C:
				t.Fatal("installed agent did not record its environment")
			case <-tick.C:
			}
		}
	}
	if out, err := h.run(stale, "--token", "new-token", "--connect-mode", "server_dial", "--driver", "none", "--supervisor", "nohup"); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	assertEnvironment()
	if err := os.Remove(captured); err != nil {
		t.Fatal(err)
	}
	command := exec.Command(filepath.Join(h.bin, "sh"), filepath.Join(h.stateDir, "agent-restart.sh"))
	command.Env = append([]string{"PATH=" + h.bin, "CALLS=" + h.calls}, stale...)
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("restart: %v\n%s", err, out)
	}
	assertEnvironment()
}
