package deploy

import (
	"slices"
	"strings"

	"aiseed.ai/aiseed/internal/accelerator"
	"aiseed.ai/aiseed/internal/server/dockerlimits"
	"aiseed.ai/aiseed/internal/server/messages"
)

// EnvHostAccess lists the environment keys of ADR 0095that are
// judged like host access, in key order: a vendor's device switch turned on
// (refused unless the platform setting allows host access), and a
// platform-owned key with a value (refused whatever the setting says). A
// switch left at its off value, or a key left empty, takes nothing. The
// key of an item is its name and value, so an edit keeps the same setting
// and nothing else.
func EnvHostAccess(env map[string]string) []HostAccess {
	var items []HostAccess
	for _, name := range sortedEnvKeys(env) {
		declared, ok := accelerator.RuntimeEnvOf(name)
		if !ok {
			continue
		}
		value := strings.TrimSpace(env[name])
		switch declared.Class {
		case accelerator.RuntimeEnvDeviceSwitch:
			if value == "" || strings.EqualFold(value, declared.Off) {
				continue
			}
			items = append(items, HostAccess{EnvKey: name, key: "env:" + name + "=" + value})
		case accelerator.RuntimeEnvPlatformOwned:
			if value == "" {
				continue
			}
			items = append(items, HostAccess{EnvKey: name, Owned: true, key: "env:" + name + "=" + value})
		}
	}
	return items
}

// RuntimeEnvWarnings names, in key order, the environment keys of ADR 0095
// decision 8 that are accepted but do not do what they say: a card
// selection key, which the agent makes unread at every start, and a
// runtime option, which chooses among what the node's administrator set up
// for the runtime. Either layer, template or deployment, gets them.
func RuntimeEnvWarnings(env map[string]string) []messages.Warning {
	var warnings []messages.Warning
	for _, name := range sortedEnvKeys(env) {
		declared, ok := accelerator.RuntimeEnvOf(name)
		if !ok {
			continue
		}
		switch declared.Class {
		case accelerator.RuntimeEnvCardSelection:
			warnings = append(warnings, messages.NewWarning(messages.WarningEnvIgnored, map[string]any{"key": name}))
		case accelerator.RuntimeEnvRuntimeOption:
			warnings = append(warnings, messages.NewWarning(messages.WarningEnvVendorRuntimeOption, map[string]any{"key": name}))
		}
	}
	return warnings
}

// DockerArgAnnotationWarnings names each --annotation among docker args
// whose key does not ask for CDI devices (ADR 0095): a runtime
// can still read its own annotations, so it is warned about, not refused.
// An annotation that asks for CDI devices is host access
// (DockerArgHostAccess) and named there instead.
func DockerArgAnnotationWarnings(args []string) []messages.Warning {
	args = dockerlimits.OptionArgs(args)
	var warnings []messages.Warning
	for _, index := range dockerlimits.OptionIndexes(args) {
		arg := args[index]
		token := strings.TrimSpace(arg)
		if dockerOptionName(token) != "--annotation" {
			continue
		}
		value, inline := writtenOptionValue(token)
		if !inline && index+1 < len(args) {
			value = strings.TrimSpace(args[index+1])
			// The annotation is named with its value, wherever it is written.
			token += " " + value
		}
		if key, _, _ := strings.Cut(value, "="); CDIAnnotationKey(key) {
			continue
		}
		warnings = append(warnings, messages.NewWarning(messages.WarningDockerArgAnnotation, map[string]any{"arg": token}))
	}
	return warnings
}

// LaunchLayerWarnings are the warnings one layer's own environment and
// docker args get whoever wrote them (ADR 0095).
func LaunchLayerWarnings(env map[string]string, dockerArgs []string) []messages.Warning {
	return append(RuntimeEnvWarnings(env), DockerArgAnnotationWarnings(dockerArgs)...)
}

func sortedEnvKeys(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
