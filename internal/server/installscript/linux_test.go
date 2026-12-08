package installscript

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A Linux node whose uid has no name (a container started with an arbitrary
// uid, as the CI runner is) installs: only the Mac path asks for a user name,
// and `id -un` fails there with "cannot find name for user ID".
func TestScriptOnLinuxNeedsNoUserName(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	for _, tool := range []string{"sh", "cat", "cp", "sed", "mkdir", "rm", "chmod", "mv", "printf", "echo", "nohup", "tr", "awk", "sleep", "tail"} {
		real, err := exec.LookPath(tool)
		if err != nil {
			t.Skipf("no %s", tool)
		}
		if err := os.Symlink(real, filepath.Join(dir, tool)); err != nil {
			t.Fatal(err)
		}
	}
	stub := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	stub("uname", `case "$1" in -m) echo x86_64 ;; -s) echo Linux ;; esac`)
	stub("id", `case "$1" in -u) echo 998 ;; -g) echo 998 ;; *) echo "id: cannot find name for user ID 998" >&2; exit 1 ;; esac`)
	stub("curl", `while [ $# -gt 0 ]; do [ "$1" = "-o" ] && printf '#!/bin/sh\nexit 0\n' > "$2"; shift; done`)
	installDir := filepath.Join(t.TempDir(), "agent")
	cmd := exec.Command(filepath.Join(dir, "sh"), "-c", Script, "install.sh", "--server", "http://gw:8800", "--token", "t", "--install-dir", installDir)
	cmd.Env = []string{"PATH=" + dir, "HOME=" + home, "AISEED_NO_SYSTEMD=1", "AISEED_WAIT_AGENT_SECONDS=0"}
	out, err := cmd.CombinedOutput()
	if err != nil || strings.Contains(string(out), "cannot find name") {
		t.Fatalf("install = %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(installDir, "aiseed-agent")); err != nil {
		t.Fatalf("agent not installed: %v\n%s", err, out)
	}
}

// A nohup agent that dies right after starting — a configuration the agent
// refuses, a state directory whose lock an earlier agent still holds — fails
// the install with the log's tail, instead of reporting success while the
// host keeps running whatever it had. An agent that stays up installs clean.
func TestScriptFailsWhenTheNohupAgentDiesAtOnce(t *testing.T) {
	for _, tc := range []struct {
		name    string
		agent   string // the installed agent binary
		wantErr bool
	}{
		// The agent binary answers configure and exits; the run under test is
		// the nohup start below it, so the stub reads configure's token off
		// stdin and dies only when it is run.
		{name: "dies at once", agent: "#!/bin/sh\n[ \"$1\" = configure ] && { read -r token; exit 0; }\nexit 3\n", wantErr: true},
		{name: "stays up", agent: "#!/bin/sh\n[ \"$1\" = configure ] && { read -r token; exit 0; }\nsleep 30\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, home := t.TempDir(), t.TempDir()
			for _, tool := range []string{"sh", "cat", "cp", "sed", "mkdir", "rm", "chmod", "mv", "printf", "echo", "nohup", "tr", "awk", "sleep", "tail", "kill"} {
				real, err := exec.LookPath(tool)
				if err != nil {
					t.Skipf("no %s", tool)
				}
				if err := os.Symlink(real, filepath.Join(dir, tool)); err != nil {
					t.Fatal(err)
				}
			}
			stub := func(name, body string) {
				if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			stub("uname", `case "$1" in -m) echo x86_64 ;; -s) echo Linux ;; esac`)
			stub("id", `case "$1" in -u|-g) echo 0 ;; esac`)
			// The chosen agent binary is planted the way the script's own
			// AISEED_AGENT_BINARY hook plants one.
			agentBin := filepath.Join(dir, "planted-agent")
			if err := os.WriteFile(agentBin, []byte(tc.agent), 0o755); err != nil {
				t.Fatal(err)
			}
			installDir, stateDir := filepath.Join(t.TempDir(), "agent"), filepath.Join(t.TempDir(), "aiseed")
			cmd := exec.Command(filepath.Join(dir, "sh"), "-c", Script, "install.sh",
				"--server", "http://gw:8800", "--token", "t", "--install-dir", installDir, "--state-dir", stateDir)
			// One second of waiting is enough to tell a live agent from a
			// dead one; the nohup start already points its output elsewhere,
			// so a live sleeper cannot hold this test's pipes.
			cmd.Env = []string{"PATH=" + dir, "HOME=" + home, "AISEED_NO_SYSTEMD=1",
				"AISEED_AGENT_BINARY=" + agentBin, "AISEED_WAIT_AGENT_SECONDS=1"}
			out, err := cmd.CombinedOutput()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("install of a dying agent reported success:\n%s", out)
				}
				if !strings.Contains(string(out), "agent exited right after starting") {
					t.Fatalf("failure does not say the agent exited:\n%s", out)
				}
				return
			}
			if err != nil {
				t.Fatalf("install = %v\n%s", err, out)
			}
		})
	}
}

// --no-systemd runs the agent under nohup and leaves a aiseed-agent unit for
// another node's state directory alone, so one host can run several agents;
// --clean-existing retires whatever unit is there. The unit that runs in this
// state directory is this install's own and goes without being asked: its agent
// holds the state directory's lock, so a nohup agent started beside it would
// wait for that lock and exit, leaving the host running the node it had.
// AISEED_NO_SYSTEMD=1 (hermetic installers) never touches the unit at all.
func TestScriptNoSystemdRetiresTheUnitOnlyWhenAsked(t *testing.T) {
	for _, tc := range []struct {
		name   string
		args   []string
		env    string
		retire bool
		quiet  bool // a hermetic install must not even read the unit
	}{
		{name: "no-systemd", args: []string{"--no-systemd"}},
		{name: "clean-existing", args: []string{"--no-systemd", "--clean-existing"}, retire: true},
		{name: "env", env: "AISEED_NO_SYSTEMD=1", quiet: true},
		{name: "env-clean-existing", args: []string{"--clean-existing"}, env: "AISEED_NO_SYSTEMD=1", quiet: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, home := t.TempDir(), t.TempDir()
			for _, tool := range []string{"sh", "cat", "cp", "sed", "mkdir", "chmod", "mv", "printf", "echo", "nohup", "tr", "awk"} {
				real, err := exec.LookPath(tool)
				if err != nil {
					t.Skipf("no %s", tool)
				}
				if err := os.Symlink(real, filepath.Join(dir, tool)); err != nil {
					t.Fatal(err)
				}
			}
			realRM, err := exec.LookPath("rm")
			if err != nil {
				t.Skip("no rm")
			}
			calls := filepath.Join(t.TempDir(), "calls.log")
			stub := func(name, body string) {
				if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			stub("uname", `case "$1" in -m) echo x86_64 ;; -s) echo Linux ;; esac`)
			stub("id", `case "$1" in -u|-g) echo 0 ;; esac`)
			stub("curl", `while [ $# -gt 0 ]; do [ "$1" = "-o" ] && printf '#!/bin/sh\nexit 0\n' > "$2"; shift; done`)
			stub("systemctl", `echo "systemctl $*" >> "$CALLS"`)
			stub("rm", `echo "rm $*" >> "$CALLS"
for f; do case "$f" in /etc/*) ;; *) "$REAL_RM" "$f" 2>/dev/null || true ;; esac; done`)
			installDir := filepath.Join(t.TempDir(), "agent")
			args := append([]string{"-c", Script, "install.sh", "--server", "http://gw:8800", "--token", "t", "--install-dir", installDir}, tc.args...)
			cmd := exec.Command(filepath.Join(dir, "sh"), args...)
			// The stub agent exits at once; the post-start check has a test
			// of its own with a chosen agent, not this one.
			cmd.Env = []string{"PATH=" + dir, "HOME=" + home, "CALLS=" + calls, "REAL_RM=" + realRM, "AISEED_WAIT_AGENT_SECONDS=0"}
			if tc.env != "" {
				cmd.Env = append(cmd.Env, tc.env)
			}
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(out), "starting agent in background") {
				t.Fatalf("install = %v\n%s", err, out)
			}
			log, _ := os.ReadFile(calls)
			retired := strings.Contains(string(log), "systemctl disable --now aiseed-agent") &&
				strings.Contains(string(log), "rm -f /etc/systemd/system/aiseed-agent.service")
			if tc.quiet && strings.Contains(string(log), "systemctl") {
				t.Fatalf("a hermetic install touched systemd:\n%s", log)
			}
			if !tc.retire && (strings.Contains(string(log), "systemctl disable") ||
				strings.Contains(string(log), "systemctl enable") ||
				strings.Contains(string(log), "systemctl restart")) {
				t.Fatalf("install changed systemd without --clean-existing:\n%s", log)
			}
			if retired != tc.retire {
				t.Fatalf("unit retired = %v, want %v\n%s", retired, tc.retire, log)
			}
			if strings.Contains(string(log), "systemctl enable") {
				t.Fatalf("no-systemd install enabled the unit:\n%s", log)
			}
			if _, err := os.Stat(filepath.Join(installDir, "agent-restart.sh")); err != nil {
				t.Fatalf("nohup install left no restart script: %v", err)
			}
		})
	}
}
