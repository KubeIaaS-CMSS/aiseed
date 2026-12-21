// Package containerargs parses Docker-compatible container options without
// treating an option's consumed string values as further options.
package containerargs

import "strings"

// Docker run's non-boolean flags consume one following argument even when
// that value starts with '-'. These names cover Docker's run flags and the
// nerdctl extensions accepted in container options. Unknown flags are never
// assumed to be booleans when migrating a following resource-looking token.
var valueOptions = strings.Fields(`--add-host --annotation --attach --blkio-weight --blkio-weight-device
--cpus --cpu-quota --cpu-period --memory --memory-swap --memory-reservation --cgroup-conf --cgroup-manager
--cap-add --cap-drop --cgroup-parent --cgroupns --cidfile --cpu-rt-period --cpu-rt-runtime --cpuset-cpus --cpuset-mems
--device --device-cgroup-rule --device-read-bps --device-read-iops --device-write-bps --device-write-iops
--dns --dns-option --dns-opt --dns-search --domainname --entrypoint --env --env-file --expose --gpus --group-add
--health-cmd --health-interval --health-retries --health-start-interval --health-start-period --health-timeout
--hostname --ip --ip6 --ipc --isolation --label --label-file --link --link-local-ip --log-driver --log-opt
--mac-address --mount --name --network --net --network-alias --oom-score-adj --pid --pids-limit --platform
--publish --pull --restart --runtime --security-opt --shm-size --stop-signal --stop-timeout --storage-opt
--sysctl --tmpfs --ulimit --user --userns --uts --volume --volume-driver --volumes-from --workdir
--address --host --namespace --data-root --storage-driver --cni-path --cni-netconfpath --context --config --userns-remap
--cpu-shares --pidfile --init-binary --cdi-spec-dirs --snapshotter --hosts-file --ipfs-address --rootfs-propagation --detach-keys --memory-swappiness`)
var boolOptions = strings.Fields(`--detach --disable-content-trust --help --init --interactive --no-healthcheck
--oom-kill-disable --privileged --publish-all --read-only --rm --sig-proxy --tty --use-api-socket --rootfs`)

// RuntimeContextOption identifies CLI configuration selected by the agent,
// shared by resource probes and all lifecycle operations. Per-run overrides
// would probe one runtime and execute against another.
func RuntimeContextOption(name string) bool {
	switch name {
	case "--address", "--host", "--namespace", "--data-root", "--snapshotter", "--storage-driver",
		"--cni-path", "--cni-netconfpath", "--context", "--config", "--cdi-spec-dirs":
		return true
	}
	return false
}

// RuntimeContextName also recognizes inherited endpoint/namespace short flags
// inside a short-option bundle, stopping at the first value-taking letter.
func RuntimeContextName(token string) string {
	name := strings.SplitN(token, "=", 2)[0]
	if RuntimeContextOption(name) {
		return name
	}
	if strings.HasPrefix(token, "--") || !strings.HasPrefix(token, "-") {
		return ""
	}
	for i := 1; i < len(token); i++ {
		switch token[i] {
		case 'H':
			return "--host"
		case 'a':
			return "--address"
		case 'n':
			return "--namespace"
		}
		if strings.IndexByte(ShortValueLetters, token[i]) >= 0 || strings.IndexByte(ShortBoolLetters, token[i]) < 0 {
			break
		}
	}
	return ""
}

// ShortBoolLetters are Docker-compatible short options without a value.
const ShortBoolLetters = "ditP"

// ShortValueLetters are the Docker-compatible short options that consume a value.
const ShortValueLetters = "acehlmpuvwHn"

// TakesSeparateValue reports whether an option consumes the next argv entry.
// Unknown options never consume a separate value on the platform's behalf.
func TakesSeparateValue(token string) (takes, known bool) {
	if strings.HasPrefix(token, "--") {
		name, inline := token, false
		if at := strings.IndexAny(token, "= \t"); at >= 0 {
			name, inline = token[:at], true
		}
		for _, option := range valueOptions {
			if name == option {
				return !inline, true
			}
		}
		for _, option := range boolOptions {
			if name == option {
				return false, true
			}
		}
		return false, false
	}
	if !strings.HasPrefix(token, "-") || len(token) < 2 {
		return false, true
	}
	for i := 1; i < len(token); i++ {
		if strings.IndexByte(ShortValueLetters, token[i]) >= 0 {
			return i == len(token)-1, true
		}
		if strings.IndexByte(ShortBoolLetters, token[i]) < 0 {
			return false, false
		}
	}
	return false, true
}

// OptionArgv turns authored option rows into the exact argv used at launch.
// A row consumed by a preceding option is a literal value, even if it contains
// spaces or resembles another option. Sources maps argv positions to input rows.
func OptionArgv(rows []string) (args []string, sources []int) {
	appendArg := func(arg string, source int) {
		args = append(args, arg)
		sources = append(sources, source)
	}
	for i := 0; i < len(rows); i++ {
		source := i
		token := strings.TrimSpace(rows[i])
		for {
			if !strings.HasPrefix(token, "-") {
				appendArg(token, source)
				break
			}
			at := strings.IndexAny(token, "= \t")
			if at >= 0 && token[at] != '=' {
				head, tail := token[:at], strings.TrimSpace(token[at+1:])
				// An attached short-option value may itself contain spaces.
				attached := false
				if !strings.HasPrefix(head, "--") {
					for j := 1; j < len(head); j++ {
						if strings.IndexByte(ShortValueLetters, head[j]) >= 0 {
							attached = j < len(head)-1
							break
						}
					}
				}
				if !attached {
					appendArg(head, source)
					if takes, _ := TakesSeparateValue(head); takes {
						appendArg(tail, source)
						break
					}
					token = tail
					continue
				}
			}
			appendArg(token, source)
			if takes, _ := TakesSeparateValue(token); takes && i+1 < len(rows) {
				i++
				appendArg(rows[i], i)
			}
			break
		}
	}
	return args, sources
}

// OptionArgs is the arity-aware canonical argv shared by policy and execution.
func OptionArgs(rows []string) []string {
	args, _ := OptionArgv(rows)
	return args
}

// OptionIndexes visits options rather than their payloads. Consumers may
// classify an option by its original index without treating label, hostname,
// environment or other string values as additional command-line options.
func OptionIndexes(args []string) []int {
	var indexes []int
	for i := 0; i < len(args); i++ {
		token := strings.TrimSpace(args[i])
		if token == "--" {
			break
		}
		if strings.HasPrefix(token, "-") {
			indexes = append(indexes, i)
		}
		if takes, _ := TakesSeparateValue(token); takes && i+1 < len(args) {
			i++
		}
	}
	return indexes
}

// OptionSyntaxError identifies an authored argument that could select an image
// or terminate option parsing before platform-owned arguments are appended.
type OptionSyntaxError struct{ Argument string }

func (e *OptionSyntaxError) Error() string {
	return "docker argument is not an option or a consumed option value: " + e.Argument
}

// ValidateOptionSyntax reserves IMAGE and command selection to the platform.
// Only a known value-taking option may consume a separate positional value.
func ValidateOptionSyntax(args []string) error {
	flat := OptionArgs(args)
	for i := 0; i < len(flat); i++ {
		token := strings.TrimSpace(flat[i])
		if token == "--" || token == "-" || !strings.HasPrefix(token, "-") {
			return &OptionSyntaxError{Argument: flat[i]}
		}
		takes, _ := TakesSeparateValue(token)
		if takes {
			if i+1 >= len(flat) {
				return &OptionSyntaxError{Argument: flat[i]}
			}
			i++
		}
	}
	return nil
}
