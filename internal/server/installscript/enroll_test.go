package installscript

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// enrollAgentStub is the agent binary of a shared-token install: configure
// writes what the real one does for --enroll, the shared token read from stdin
// as ENROLL_TOKEN and no TOKEN, so the agent trades it for a node token of its
// own on the first start.
const enrollAgentStub = `#!/bin/sh
echo "agent $*" >> "$CALLS"
if [ "$1" = configure ]; then
  shift
  state=""; server=""; enroll=0
  while [ $# -gt 0 ]; do
    case "$1" in --state) state="$2"; shift 2 ;; --server) server="$2"; shift 2 ;; --enroll) enroll=1; shift ;; *) shift ;; esac
  done
  read -r token
  if [ "$enroll" = 1 ]; then
    printf 'SERVER=%s\nTOKEN=\nENROLL_TOKEN=%s\n' "$server" "$token" > "$state/aiseed-agent.conf"
  else
    printf 'SERVER=%s\nTOKEN=%s\n' "$server" "$token" > "$state/aiseed-agent.conf"
  fi
fi
if [ "$1" = run ]; then
  echo "run-env token=${AISEED_NODE_ENROLL_TOKEN-unset}" >> "$CALLS"
fi
exit 0
`

func enrollHost(t *testing.T) *linuxHost {
	t.Helper()
	h := newLinuxHost(t)
	if err := os.WriteFile(h.uploaded, []byte(enrollAgentStub), 0o755); err != nil {
		t.Fatal(err)
	}
	return h
}

// The shared token reaches the installer in its environment — never in an
// argument list ps shows — and is recorded as an enrollment, not as a node
// token: the agent trades it for one of its own on the first start.
func TestScriptInstallsASharedEnrollmentTokenFromTheEnvironment(t *testing.T) {
	h := enrollHost(t)
	out, err := h.run([]string{"AISEED_NODE_ENROLL_TOKEN=shared-token", "AISEED_NO_SYSTEMD=1"}, "--server", "http://gw:8800")
	if err != nil {
		t.Fatalf("install = %v\n%s", err, out)
	}
	calls := h.read(h.calls)
	if strings.Contains(calls, "shared-token") || strings.Contains(out, "shared-token") {
		t.Fatalf("the shared token reached an argument list or the output:\n%s\n%s", calls, out)
	}
	if !strings.Contains(calls, "configure") || !strings.Contains(calls, "--enroll") {
		t.Fatalf("configure was not told this is an enrollment:\n%s", calls)
	}
	if conf := h.read(filepath.Join(h.stateDir, "aiseed-agent.conf")); conf != "SERVER=http://gw:8800\nTOKEN=\nENROLL_TOKEN=shared-token\n" {
		t.Fatalf("configuration = %q", conf)
	}
}

// The shared token does not stay in the environment of the agent the install
// starts, nor in the restart script that starts it again.
func TestScriptSharedEnrollmentDoesNotStayInTheAgentsEnvironment(t *testing.T) {
	h := enrollHost(t)
	out, err := h.run([]string{"AISEED_NODE_ENROLL_TOKEN=shared-token", "AISEED_NO_SYSTEMD=1"}, "--server", "http://gw:8800")
	if err != nil {
		t.Fatalf("install = %v\n%s", err, out)
	}
	h.waitForCall("run-env token=unset")
	restart := h.read(filepath.Join(h.stateDir, "agent-restart.sh"))
	if !strings.Contains(restart, "unset AISEED_NODE_ENROLL_TOKEN") || strings.Contains(restart, "shared-token") {
		t.Fatalf("restart script:\n%s", restart)
	}
}

// --enroll-token is the same enrollment in its explicit form, for offline
// packages and automation that pass it as an argument.
func TestScriptAcceptsTheSharedEnrollmentTokenAsAnArgument(t *testing.T) {
	h := enrollHost(t)
	out, err := h.run([]string{"AISEED_NO_SYSTEMD=1"}, "--server", "http://gw:8800", "--enroll-token", "shared-token")
	if err != nil {
		t.Fatalf("install = %v\n%s", err, out)
	}
	if conf := h.read(filepath.Join(h.stateDir, "aiseed-agent.conf")); conf != "SERVER=http://gw:8800\nTOKEN=\nENROLL_TOKEN=shared-token\n" {
		t.Fatalf("configuration = %q", conf)
	}
}

// An enrollment install onto a host that already runs its own agent takes that
// agent over through the unit: the shared token is the site's and the UI issues
// a new one with every command, so it cannot identify the node. Treating the
// host's own unit as another node's started a second agent beside it, and that
// agent then waited for the state directory's lock and exited — the install
// rewrote the configuration and the host kept running the node it had.
func TestScriptEnrollTakesOverTheUnitOfItsOwnStateDirectory(t *testing.T) {
	requireSystemd(t)
	for _, tc := range []struct {
		name string
		own  bool
	}{
		{name: "its own state directory", own: true},
		{name: "another node's state directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := enrollHost(t)
			if err := os.MkdirAll(h.stateDir, 0o755); err != nil {
				t.Fatal(err)
			}
			// The node an earlier per-node install enrolled.
			oldConf := "SERVER=http://gw:8800\nTOKEN=old-node-token\n"
			if err := os.WriteFile(filepath.Join(h.stateDir, "aiseed-agent.conf"), []byte(oldConf), 0o600); err != nil {
				t.Fatal(err)
			}
			unitState := h.stateDir
			if !tc.own {
				unitState = t.TempDir()
			}
			h.withUnit("--state " + unitState)
			out, err := h.run([]string{"AISEED_NODE_ENROLL_TOKEN=shared-token"}, "--server", "http://gw:8800", "--supervisor", "keep")
			if err != nil {
				t.Fatalf("install = %v\n%s", err, out)
			}
			calls := h.read(h.calls)
			tookOver := strings.Contains(calls, "tee /etc/systemd/system/aiseed-agent.service") &&
				strings.Contains(calls, "systemctl restart aiseed-agent")
			if tookOver != tc.own {
				t.Fatalf("took the unit over = %v, want %v\n%s", tookOver, tc.own, calls)
			}
			if conf := h.read(filepath.Join(h.stateDir, "aiseed-agent.conf")); !strings.Contains(conf, "ENROLL_TOKEN=shared-token") {
				t.Fatalf("configuration = %q", conf)
			}
		})
	}
}

// An install that cannot use systemd retires the unit that runs in its state
// directory: that unit's agent holds the state directory's lock, so the agent
// this install starts would wait for the lock and exit, leaving the host on the
// node it had. A unit for another directory is another node's and stays.
func TestScriptNoSystemdRetiresTheUnitOfItsOwnStateDirectory(t *testing.T) {
	for _, tc := range []struct {
		name    string
		own     bool
		retires bool
	}{
		{name: "its own state directory", own: true, retires: true},
		{name: "another node's state directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := enrollHost(t)
			if err := os.MkdirAll(h.stateDir, 0o755); err != nil {
				t.Fatal(err)
			}
			oldConf := "SERVER=http://gw:8800\nTOKEN=old-node-token\n"
			if err := os.WriteFile(filepath.Join(h.stateDir, "aiseed-agent.conf"), []byte(oldConf), 0o600); err != nil {
				t.Fatal(err)
			}
			unitState := h.stateDir
			if !tc.own {
				unitState = t.TempDir()
			}
			h.withUnit("--state " + unitState)
			out, err := h.run([]string{"AISEED_NODE_ENROLL_TOKEN=shared-token"}, "--server", "http://gw:8800", "--no-systemd")
			if err != nil {
				t.Fatalf("install = %v\n%s", err, out)
			}
			calls := h.read(h.calls)
			retired := strings.Contains(calls, "systemctl disable --now aiseed-agent")
			if retired != tc.retires {
				t.Fatalf("retired the unit = %v, want %v\n%s", retired, tc.retires, calls)
			}
			if !strings.Contains(out, "started via nohup") {
				t.Fatalf("output:\n%s", out)
			}
		})
	}
}

// An agent the server dials cannot enroll: it never contacts the server, so
// it could not trade the shared token for a node token of its own.
func TestScriptRefusesASharedEnrollmentTokenForAServerDialedAgent(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  []string
		args []string
	}{
		{name: "environment", env: []string{"AISEED_NODE_ENROLL_TOKEN=shared-token"}, args: []string{"--connect-mode", "server_dial"}},
		{name: "argument", args: []string{"--connect-mode", "server_dial", "--enroll-token", "shared-token"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := enrollHost(t)
			args := append([]string{"--server", "http://gw:8800"}, tc.args...)
			out, err := h.run(append(tc.env, "AISEED_NO_SYSTEMD=1"), args...)
			if err == nil || !strings.Contains(out, "requires an agent that dials the server") {
				t.Fatalf("install = %v\n%s", err, out)
			}
			if strings.Contains(h.read(h.calls), "configure") {
				t.Fatalf("a refused install went on:\n%s", h.read(h.calls))
			}
		})
	}
}
