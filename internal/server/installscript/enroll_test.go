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
