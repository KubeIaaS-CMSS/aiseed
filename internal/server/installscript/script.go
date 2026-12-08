// Package installscript holds the agent installer shell script. It is a leaf:
// the server serves it, the SSH onboarding runs it on Linux and macOS, and
// the offline package runs it; none may hold a second copy of how a node
// records its configuration or registers its agent service.
package installscript

import (
	"strconv"
	"strings"

	"aiseed.ai/aiseed/internal/accelerator"
	"aiseed.ai/aiseed/internal/agentconf"
	"aiseed.ai/aiseed/internal/launchd"
)

// Script is the agent installer, served as /install.sh for curl|sh. It puts
// the agent binary in place — the one AISEED_AGENT_BINARY names (the SSH
// onboarding uploads it, the offline package unpacks it), else a download
// from --server — records the node's configuration in the state directory
// (aiseed-agent configure, package agentconf), and starts
// `aiseed-agent run --state DIR` under a systemd unit or nohup; on an Apple
// silicon Mac the binary registers its own launchd job (aiseed-agent
// install-service, package launchd).
//
// The script is the same for every request. The server address and the
// per-node token come from the install command (--server, --token): the server
// never guesses the address a node should dial, and the token is never
// injected into a public script. When the server dials the agent
// (--connect-mode server_dial) there is no server address at all.
//
// A whole fleet installs from one shared token (--enroll-token,
// AISEED_NODE_ENROLL_TOKEN in place of --token): the agent trades it for its
// own node token on the first start and creates its node record itself.
//
// A Slurm cluster's health check installs an agent with the cluster entry's
// enrollment token instead of a node token (AISEED_SLURM_ENROLL_TOKEN, or
// --token, with --slurm-node or AISEED_SLURM_NODE naming the node in Slurm):
// the token is recorded as the agent's enrollment, which it trades for a node
// token of its own on every start. --run-as USER (AISEED_RUN_AS) runs the
// agent's systemd unit as that existing account, owning the install and state
// directories.
//
// --supervisor chooses what keeps a Linux agent running: systemd (the
// aiseed-agent unit when systemd runs and the install may write it, else
// nohup), nohup (never touches the unit; several agents may run from their own
// directories), or keep (the way the host already runs this agent: nohup when
// it was a nohup install, else systemd).
var Script = strings.NewReplacer(
	"@MIN_MACOS@", strconv.Itoa(accelerator.MinimumMacOSMajor),
	"@MAC_DIR_FUNCS@", MacInstallDirFuncs,
	"@CONF_FUNCS@", agentconf.ShellFuncs,
	"@CLEAR_LAUNCH_ENV@", clearLaunchEnv,
).Replace(script)

// The installer has already resolved environment defaults and explicit flags
// into the configuration file. Do not let inherited launch overrides apply a
// second time, including when the generated restart script is run later. The
// Slurm enrollment is among them: the token is in the configuration file, and
// must not stay in the environment of the agent (or of what it starts) either.
const clearLaunchEnv = `unset AISEED_SERVER AISEED_TOKEN AISEED_CONNECT_MODE AISEED_SERVER_DIAL_LISTEN
unset AISEED_RUNTIME_DRIVER AISEED_RUNTIME_MOUNT_ROOT AISEED_UDOCKER_BUNDLE
unset AISEED_NODE_ENROLL_TOKEN
unset AISEED_SLURM_ENROLL_TOKEN AISEED_SLURM_NODE`

// MacInstallDirFuncs defines gw_mac_install_dir HOME [SYSTEM_DIR], which
// prints where an install that names no directory puts a Mac's agent: where an
// earlier install left one (its models stay with it), else HOME/aiseed.
// SYSTEM_DIR stands in for /opt/aiseed in hermetic tests. The script decides
// with it, and the SSH onboarding runs it to report the directory beforehand.
var MacInstallDirFuncs = strings.NewReplacer(
	"@SYSTEM_DIR@", launchd.LegacySystemInstallDir,
	"@LEGACY_HOME_DIR@", launchd.LegacyHomeInstallDir,
	"@HOME_DIR@", launchd.HomeInstallDir,
	"@CONF_FILE@", agentconf.FileName,
).Replace(`gw_mac_install_dir() {
  for gw_dir in "$1/@HOME_DIR@" "${2:-@SYSTEM_DIR@}" "$1/@LEGACY_HOME_DIR@"; do
    if [ -e "$gw_dir/@CONF_FILE@" ] || [ -x "$gw_dir/aiseed-agent" ]; then
      printf '%s' "$gw_dir"
      return 0
    fi
  done
  printf '%s' "$1/@HOME_DIR@"
}`)

const script = `#!/bin/sh
set -eu

SERVER_URL=""
TOKEN=""
ENROLL_TOKEN="${AISEED_NODE_ENROLL_TOKEN:-}"
ENROLL=0
INSTALL_DIR="${AISEED_INSTALL_DIR:-/opt/aiseed}"
INSTALL_DIR_GIVEN="${AISEED_INSTALL_DIR:+1}"
CONNECT_MODE="${AISEED_CONNECT_MODE:-agent_dial}"
LISTEN_ADDR="${AISEED_SERVER_DIAL_LISTEN:-}"
RUNTIME_DRIVER="${AISEED_RUNTIME_DRIVER:-}"
RUNTIME_MOUNT_ROOT="${AISEED_RUNTIME_MOUNT_ROOT:-}"
UDOCKER_BUNDLE="${AISEED_UDOCKER_BUNDLE:-}"
SUPERVISOR=systemd
# Set AISEED_NO_SYSTEMD=1 in hermetic installers/tests to force the
# supervisor-free fallback without touching the host's systemd unit.
if [ "${AISEED_NO_SYSTEMD:-0}" = "1" ]; then SUPERVISOR=nohup; fi
# A nohup install runs the agent beside whatever the host already runs; only
# --clean-existing as well retires a aiseed-agent unit an earlier install
# left.
CLEAN_EXISTING=""
STATE_DIR="${AISEED_STATE_DIR:-}"
# A Slurm node's agent holds its cluster entry's enrollment token (see above).
SLURM_NODE="${AISEED_SLURM_NODE:-}"
RUN_AS="${AISEED_RUN_AS:-}"
# --no-sudo installs with the caller's own rights although sudo works: the SSH
# onboarding passes it when sudo could not claim the install directory and it
# fell back to one the user can write.
NO_SUDO=""

while [ $# -gt 0 ]; do
  case "$1" in
    --token) TOKEN="$2"; shift 2 ;;
    --enroll-token) ENROLL_TOKEN="$2"; ENROLL=1; shift 2 ;;
    --server) SERVER_URL="$2"; shift 2 ;;
    --connect-mode) CONNECT_MODE="$2"; shift 2 ;;
    --listen) LISTEN_ADDR="$2"; shift 2 ;;
    --driver) RUNTIME_DRIVER="$2"; shift 2 ;;
    --mount-root) RUNTIME_MOUNT_ROOT="$2"; shift 2 ;;
    --udocker-bundle) UDOCKER_BUNDLE="$2"; shift 2 ;;
    --state) STATE_DIR="$2"; shift 2 ;;
    --install-dir) INSTALL_DIR="$2"; INSTALL_DIR_GIVEN=1; shift 2 ;;
    --supervisor) SUPERVISOR="$2"; shift 2 ;;
    --no-systemd) SUPERVISOR=nohup; shift ;;
    --clean-existing) CLEAN_EXISTING=1; shift ;;
    --no-sudo) NO_SUDO=1; shift ;;
    --slurm-node) SLURM_NODE="$2"; shift 2 ;;
    --run-as) RUN_AS="$2"; shift 2 ;;
    *) shift ;;
  esac
done
SERVER_URL="${SERVER_URL%/}"
# A shared token in the environment is the same enrollment as --enroll-token:
# it is traded for a node token of this host's own, never recorded as one.
if [ -n "$ENROLL_TOKEN" ]; then ENROLL=1; fi
# Shared enrollment tokens travel in the environment where possible, not in
# an argument list ps shows, and stand where a node token does.
if [ -n "$ENROLL_TOKEN" ]; then TOKEN="$ENROLL_TOKEN"; fi
if [ -n "$SLURM_NODE" ] && [ -n "${AISEED_SLURM_ENROLL_TOKEN:-}" ]; then TOKEN="$AISEED_SLURM_ENROLL_TOKEN"; fi
TOKEN_KEY=TOKEN
if [ "$ENROLL" = 1 ]; then TOKEN_KEY=ENROLL_TOKEN; fi
if [ -n "$SLURM_NODE" ]; then TOKEN_KEY=SLURM_ENROLL_TOKEN; fi
if [ "$RUN_AS" = root ]; then RUN_AS=""; fi
case "$RUN_AS" in
  *[!a-z0-9_-]*) echo "aiseed: --run-as must be a login name (lower case letters, digits, _ and -)" >&2; exit 2 ;;
esac

# The home of the person installing: under sudo, the account sudo was run from.
GW_HOME="${HOME:-}"
if [ "$(id -u)" = "0" ] && [ -n "${SUDO_USER:-}" ] && [ "$SUDO_USER" != root ]; then
  case "$SUDO_USER" in
    *[!A-Za-z0-9._-]*) ;;
    *) eval "GW_HOME=~$SUDO_USER" ;;
  esac
fi
case "$GW_HOME" in /*) ;; *) GW_HOME="" ;; esac
# A directory passed quoted ("~/aiseed", --install-dir=~/x) reaches the
# script without a shell having expanded its ~.
gw_expand_home() {
  case "$1" in
    "~") printf '%s' "${GW_HOME:-~}" ;;
    "~/"*) if [ -n "$GW_HOME" ]; then printf '%s/%s' "$GW_HOME" "${1#"~/"}"; else printf '%s' "$1"; fi ;;
    *) printf '%s' "$1" ;;
  esac
}
INSTALL_DIR="$(gw_expand_home "$INSTALL_DIR")"
STATE_DIR="$(gw_expand_home "$STATE_DIR")"

STATE_FOLLOWS_INSTALL=""
if [ -z "$STATE_DIR" ]; then STATE_DIR="$INSTALL_DIR"; STATE_FOLLOWS_INSTALL=1; fi

if [ -z "$TOKEN" ]; then
  echo "aiseed: --token is required; create a node in the UI to obtain an install command" >&2
  exit 2
fi
if [ "$ENROLL" = 1 ] && [ -n "$SLURM_NODE" ]; then
  echo "aiseed: --enroll-token and --slurm-node cannot be used together" >&2
  exit 2
fi
if [ "$ENROLL" = 1 ] && [ "$CONNECT_MODE" = "server_dial" ]; then
  echo "aiseed: --enroll-token requires an agent that dials the server" >&2
  exit 2
fi
case "$CONNECT_MODE" in
  agent_dial)
    if [ -z "$SERVER_URL" ]; then
      echo "aiseed: --server is required when the agent connects to the server; create a node in the UI to obtain an install command" >&2
      exit 2
    fi ;;
  server_dial) ;;
  *) echo "aiseed: --connect-mode must be agent_dial or server_dial" >&2; exit 2 ;;
esac
case "$SUPERVISOR" in
  systemd|nohup|keep) ;;
  *) echo "aiseed: --supervisor must be systemd, nohup or keep" >&2; exit 2 ;;
esac
if [ -z "${AISEED_AGENT_BINARY:-}" ] && [ -z "$SERVER_URL" ]; then
  echo "aiseed: no agent binary: give --server to download one, or run the offline package" >&2
  exit 2
fi

ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) GOARCH=amd64 ;;
  aarch64|arm64) GOARCH=arm64 ;;
  *) echo "unsupported arch: $ARCH" >&2; exit 1 ;;
esac
GOOS=linux
if [ "$(uname -s)" = "Darwin" ]; then
  GOOS=darwin
  if [ "$GOARCH" != "arm64" ]; then
    echo "aiseed: macOS nodes need Apple silicon; engines use its Metal GPU" >&2
    exit 1
  fi
  MACOS_VERSION="$(sw_vers -productVersion 2>/dev/null || true)"
  if ! [ "${MACOS_VERSION%%.*}" -ge @MIN_MACOS@ ] 2>/dev/null; then
    echo "aiseed: macOS nodes need macOS @MIN_MACOS@ or later; this Mac runs ${MACOS_VERSION:-an unknown version}" >&2
    exit 1
  fi
fi

if [ -n "${AISEED_AGENT_BINARY:-}" ]; then
  echo "aiseed: installing agent (${GOOS}/${GOARCH})"
else
  echo "aiseed: installing agent from ${SERVER_URL} (${GOOS}/${GOARCH})"
fi
SUDO=""
if [ -n "$NO_SUDO" ]; then
  :
elif [ "$(id -u)" != "0" ] && command -v sudo >/dev/null 2>&1 && sudo -n true 2>/dev/null; then
  SUDO="sudo -n"
elif [ "$GOOS" = "darwin" ] && [ "$(id -u)" != "0" ] && command -v sudo >/dev/null 2>&1 && ( exec < /dev/tty ) 2>/dev/null; then
  # On a Mac the person installing is at the keyboard: sudo asks for the
  # password on the terminal even though this script arrives on stdin. The
  # terminal must open, not merely exist: a command run over SSH without one
  # (the onboarding wizard) has /dev/tty but no terminal behind it.
  echo "aiseed: installing the agent as a launch daemon needs administrator rights"
  SUDO="sudo"
fi
@MAC_DIR_FUNCS@
if [ "$GOOS" = "darwin" ] && [ -z "$INSTALL_DIR_GIVEN" ] && [ -n "$GW_HOME" ] && { [ "$(id -u)" != "0" ] || [ -n "${SUDO_USER:-}" ]; }; then
  # A Mac is its user's own machine: the agent lives in their home, whether it
  # runs as a launch daemon (administrator rights) or a launch agent of their
  # session. An agent an earlier install left in /opt/aiseed or ~/.aiseed
  # stays there.
  INSTALL_DIR="$(gw_mac_install_dir "$GW_HOME" "${AISEED_MAC_SYSTEM_DIR:-}")"
  if [ -n "$STATE_FOLLOWS_INSTALL" ]; then STATE_DIR="$INSTALL_DIR"; fi
fi
$SUDO mkdir -p "$INSTALL_DIR" "$STATE_DIR"
if [ "$(id -u)" = "0" ] || [ -n "$SUDO" ]; then
  # A root-installed agent may execute udocker as a dedicated non-root user.
  # Keep private state files protected while allowing that user to traverse the
  # install root to the explicitly managed runtime-mounts directory.
  $SUDO chmod 0711 "$INSTALL_DIR"
fi
if [ -n "$SUDO" ]; then
  $SUDO chown "$(id -u):$(id -g)" "$INSTALL_DIR" "$STATE_DIR"
fi
BIN="$INSTALL_DIR/aiseed-agent"

# Copy or download to a temporary file, then atomically replace the live
# binary. This avoids ETXTBSY on Linux and leaves the old agent executable if
# a download fails halfway through. A binary already uploaded into place is
# used as it is.
if [ "${AISEED_AGENT_BINARY:-}" != "$BIN" ]; then
  TMP_BIN="${BIN}.tmp.$$"
  trap 'rm -f "$TMP_BIN"' EXIT
  if [ -n "${AISEED_AGENT_BINARY:-}" ]; then
    cp "$AISEED_AGENT_BINARY" "$TMP_BIN"
  else
    curl -fsSL "${SERVER_URL}/dl/aiseed-agent-${GOOS}-${GOARCH}" -o "$TMP_BIN"
  fi
  chmod +x "$TMP_BIN"
  mv -f "$TMP_BIN" "$BIN"
  trap - EXIT
fi

if [ "$(id -u)" != "0" ] && [ -n "$SUDO" ] && [ "$RUNTIME_DRIVER" = "udocker" ]; then
  # The agent service retains its existing privileges; only the udocker
  # workload account receives the device groups it needs.
  $SUDO "$BIN" grant-device-access --state "$STATE_DIR" --user udocker --create-user
fi

@CONF_FUNCS@
unit_installed() {
  command -v systemctl >/dev/null 2>&1 && systemctl cat aiseed-agent >/dev/null 2>&1
}
# The unit runs this node's agent when it runs with this node's token; a host
# may run other agents (a unit for another node, nohup ones from other
# directories) that an install or restart must leave alone.
#
# A shared installation token cannot answer this: it names the site, not the
# node, and the UI issues a new one every time it hands out a command. Comparing
# it read a host's own unit as another node's, so the install skipped the unit,
# started a nohup agent beside the one the unit still ran, and that agent then
# lost the state directory's lock and exited: the host kept the identity it had.
# The unit that runs in this install's state directory is this node's whatever
# token it was installed with.
own_unit() {
  unit_installed || return 1
  [ "$(gw_unit_value "$TOKEN_KEY")" = "$TOKEN" ] && return 0
  [ "$TOKEN_KEY" = ENROLL_TOKEN ] && [ "$(gw_unit_state)" = "$STATE_DIR" ]
}

# Decide how the agent runs, and whose agent this replaces, before the
# configuration below overwrites the file those questions read.
USE_SYSTEMD=0
if [ "$GOOS" = "linux" ] && command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ] && { [ "$(id -u)" = "0" ] || [ -n "$SUDO" ]; }; then
  case "$SUPERVISOR" in
    systemd) USE_SYSTEMD=1 ;;
    keep) if own_unit || { ! unit_installed && [ ! -e "$STATE_DIR/agent-restart.sh" ]; }; then USE_SYSTEMD=1; fi ;;
  esac
fi
if [ -n "$RUN_AS" ]; then
  # An agent that is not root needs the unit to say so, and an account the
  # installer does not create: it is the cluster's own (NIS, LDAP or local).
  if [ "$USE_SYSTEMD" != 1 ]; then
    echo "aiseed: --run-as needs the systemd supervisor and root rights to write the unit" >&2
    exit 1
  fi
  if ! id -u "$RUN_AS" >/dev/null 2>&1; then
    echo "aiseed: --run-as account $RUN_AS does not exist on this host; create it first" >&2
    exit 1
  fi
fi
OLD_SERVER=""
if [ "$USE_SYSTEMD" = 1 ] && unit_installed; then OLD_SERVER="$(gw_unit_value SERVER)"; fi
if [ -z "$OLD_SERVER" ]; then OLD_SERVER="$(gw_conf "$STATE_DIR" SERVER)"; fi
if [ -n "$OLD_SERVER" ] && [ "${OLD_SERVER%/}" != "$SERVER_URL" ]; then
  echo "aiseed: WARNING: replacing the aiseed agent installed for another server (${OLD_SERVER}); that server loses this host." >&2
fi

# The one record of how this agent connects; every start below runs
# "run --state". The token goes on stdin, not into an argument list ps shows.
set -- --state "$STATE_DIR" --connect-mode "$CONNECT_MODE" --listen "$LISTEN_ADDR" --driver "$RUNTIME_DRIVER" --mount-root "$RUNTIME_MOUNT_ROOT" --udocker-bundle "$UDOCKER_BUNDLE"
if [ -n "$SERVER_URL" ]; then set -- "$@" --server "$SERVER_URL"; fi
if [ "$ENROLL" = 1 ]; then set -- "$@" --enroll; fi
if [ -n "$SLURM_NODE" ]; then set -- "$@" --slurm-node "$SLURM_NODE"; fi
printf '%s\n' "$TOKEN" | "$BIN" configure "$@"
if [ -n "$RUN_AS" ]; then
  # The configuration is written as the installing user and holds a token the
  # agent has to read: the account that runs the agent owns what the agent
  # keeps, and the installation directory it replaces its binary in.
  $SUDO chown -R "$RUN_AS" "$INSTALL_DIR" "$STATE_DIR"
fi
@CLEAR_LAUNCH_ENV@

if [ "$GOOS" = "darwin" ]; then
  # launchd supervises the agent, and the agent registers its own job: with
  # administrator rights a launch daemon running as the installing user from boot,
  # without them a launch agent of the user's session.
  set -- --state "$STATE_DIR"
  if [ "$(id -u)" = "0" ] || [ -n "$SUDO" ]; then
    # The daemon runs as the person who installed it, never as root
    # (install-service refuses root): it starts engines and downloads models,
    # and the Metal GPU needs no privileges.
    set -- "$@" --user "${SUDO_USER:-$(id -un)}"
  fi
  $SUDO "$BIN" install-service "$@"
  echo "aiseed: installed in $INSTALL_DIR"
  exit 0
fi

PID_FILE="$STATE_DIR/aiseed-agent.pid"
# Stop the agent a previous nohup install started from this binary and state.
stop_nohup_agent() {
  [ -r "$PID_FILE" ] || return 0
  OLD_PID="$(cat "$PID_FILE" 2>/dev/null || true)"
  case "$OLD_PID" in
    ''|*[!0-9]*) ;;
    *)
      if [ -r "/proc/$OLD_PID/cmdline" ] &&
         [ "$(tr '\000' '\n' < "/proc/$OLD_PID/cmdline" | sed -n '1p')" = "$BIN" ] &&
         tr '\000' '\n' < "/proc/$OLD_PID/cmdline" | awk -v state="$STATE_DIR" 'previous == "--state" && $0 == state { found=1 } { previous=$0 } END { exit !found }'; then
        kill "$OLD_PID" 2>/dev/null || true
      fi
      ;;
  esac
}

if [ "$USE_SYSTEMD" = 1 ]; then
  # The unit supervises the agent from here on: retire a nohup one and its
  # restart script, which also marks the host as a nohup install.
  stop_nohup_agent
  rm -f "$PID_FILE" "$STATE_DIR/agent-restart.sh"
  UNIT_USER="# runs as root"
  if [ -n "$RUN_AS" ]; then UNIT_USER="User=$RUN_AS"; fi
  cat <<AISEED_AGENT_UNIT | $SUDO tee /etc/systemd/system/aiseed-agent.service >/dev/null
[Unit]
Description=aiseed agent
# Start after the container daemons so the agent finds them answering; only
# ordering, so a host without them is unaffected.
After=network-online.target docker.service containerd.service
RequiresMountsFor=$INSTALL_DIR $STATE_DIR

[Service]
$UNIT_USER
ExecStartPre=/usr/bin/test -x $BIN
ExecStart=$BIN run --state $STATE_DIR
# Keep inference containers alive when an agent reinstall restarts the service.
KillMode=process
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
AISEED_AGENT_UNIT
  $SUDO systemctl daemon-reload
  $SUDO systemctl enable aiseed-agent
  $SUDO systemctl restart aiseed-agent
  if ! $SUDO systemctl is-active --quiet aiseed-agent; then
    echo "aiseed: the agent service did not start. Recent $STATE_DIR/agent.log lines:" >&2
    tail -n 20 "$STATE_DIR/agent.log" >&2 2>/dev/null || true
    exit 1
  fi
  echo "aiseed: agent started via systemd"
else
  echo "aiseed: starting agent in background (nohup)"
  # A host whose unit runs its own agent keeps holding the state directory's
  # lock, and a nohup agent started beside it waits for that lock and exits: the
  # install would rewrite the configuration and leave the host running the node
  # it had. An install that cannot use systemd therefore retires the unit that
  # runs in this state directory, whether or not --clean-existing was given. A
  # unit for another directory is another node's and stays, and
  # AISEED_NO_SYSTEMD=1 is a hermetic installer that must not touch the host.
  # KillMode=process leaves inference containers running.
  if [ "${AISEED_NO_SYSTEMD:-0}" != "1" ] && unit_installed &&
     { [ -n "$CLEAN_EXISTING" ] || own_unit; } &&
     { [ "$(id -u)" = "0" ] || [ -n "$SUDO" ]; }; then
    echo "aiseed: removing the aiseed-agent systemd service an earlier install left."
    $SUDO systemctl disable --now aiseed-agent >/dev/null 2>&1 || true
    $SUDO rm -f /etc/systemd/system/aiseed-agent.service
    $SUDO systemctl daemon-reload >/dev/null 2>&1 || true
  fi
  stop_nohup_agent
  RESTART_SCRIPT="$STATE_DIR/agent-restart.sh"
  cat > "$RESTART_SCRIPT" <<AISEED_AGENT_RESTART
#!/bin/sh
# Regenerated by every agent install. Hosts running the systemd unit restart
# through aiseed-agent.service instead; this script is the crash and
# post-mortem restart path for nohup installs, where nothing supervises the
# agent. The agent reads its configuration from the state directory.
@CLEAR_LAUNCH_ENV@
nohup "$BIN" run --state "$STATE_DIR" >/dev/null 2>&1 &
AGENT_PID=\$!
echo "\$AGENT_PID" > "$PID_FILE"
echo "restarted agent pid \$AGENT_PID"
AISEED_AGENT_RESTART
  chmod 700 "$RESTART_SCRIPT"
  nohup "$BIN" run --state "$STATE_DIR" >/dev/null 2>&1 &
  AGENT_PID=$!
  printf '%s\n' "$AGENT_PID" > "$PID_FILE"
  # A nohup agent that cannot start (a configuration the agent refuses, a
  # state directory whose lock an earlier agent still holds) dies within
  # seconds; waiting the whole lock handover would take fifteen of them. This
  # catches the fast exits, not the ones that start and give up later: the
  # server's rejection list and the node list carry those.
  # AISEED_WAIT_AGENT_SECONDS=0 skips the check entirely (tests, and operators
  # who script the installer into something that owns supervision).
  AISEED_WAIT_AGENT_SECONDS="${AISEED_WAIT_AGENT_SECONDS:-5}"
  if [ "$AISEED_WAIT_AGENT_SECONDS" != "0" ]; then
    i=0
    while [ "$i" -lt "$AISEED_WAIT_AGENT_SECONDS" ]; do
      kill -0 "$AGENT_PID" 2>/dev/null || break
      sleep 1
      i=$((i+1))
    done
    if ! kill -0 "$AGENT_PID" 2>/dev/null; then
      echo "aiseed: the agent exited right after starting. Recent $STATE_DIR/agent.log lines:" >&2
      tail -n 20 "$STATE_DIR/agent.log" >&2 2>/dev/null || true
      exit 1
    fi
  fi
  echo "aiseed: agent started via nohup pid $AGENT_PID (logs: $STATE_DIR/agent.log)"
fi
`
