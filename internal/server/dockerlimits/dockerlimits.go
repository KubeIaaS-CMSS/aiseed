// Package dockerlimits converts legacy docker resource options without losing
// an explicit limit or changing an ambiguous configuration (ADR 0095).
package dockerlimits

import (
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"aiseed.ai/aiseed/internal/containerargs"
)

// Limits use 0 for unstated, -1 for explicitly unlimited, and positive limits.
type Limits struct{ CPUMillis, MemoryBytes int64 }

var options = map[string]bool{
	"--cpus": true, "--cpu-quota": true, "--cpu-period": true,
	"--memory": true, "--memory-swap": true, "--memory-reservation": true, "--cgroup-conf": true, "--cgroup-manager": true,
}

const shortValueLetters = containerargs.ShortValueLetters
const shortBoolLetters = containerargs.ShortBoolLetters

// Split removes only options that can be represented by the typed limits.
// Invalid, contradictory or unsupported options return the original arguments
// and an error. Duplicate valid options retain Docker's last-value precedence.
// A stated zero CPU/memory limit (or quota -1) remains explicitly unlimited.
func Split(args []string) ([]string, Limits, error) {
	original := args
	args = OptionArgs(args)
	if err := ValidateOptionSyntax(args); err != nil {
		return original, Limits{}, err
	}
	kept := make([]string, 0, len(args))
	stated := map[string]string{}
	refuse := func(option, value, reason string) ([]string, Limits, error) {
		return original, Limits{}, fmt.Errorf("cannot convert %s=%q: %s", option, value, reason)
	}
	for i := 0; i < len(args); i++ {
		token := strings.TrimSpace(args[i])
		if token == "--" {
			kept = append(kept, args[i:]...)
			break
		}
		if name := RuntimeContextName(token); name != "" {
			return refuse(name, token, "runtime context belongs to the agent")
		}
		option, value, inline, rest := limitOption(token)
		if option == "" {
			kept = append(kept, args[i])
			takes, known := takesSeparateValue(token)
			if takes && i+1 < len(args) {
				i++
				kept = append(kept, args[i])
			} else if !known && i+1 < len(args) {
				if next, _, _, _ := limitOption(strings.TrimSpace(args[i+1])); next != "" {
					return refuse(token, args[i+1], "unknown option may consume the resource-looking value")
				}
			}
			continue
		}
		if !inline {
			if i+1 >= len(args) {
				return refuse(option, "", "missing value")
			}
			i++
			value = strings.TrimSpace(args[i])
		}
		if rest != "" {
			kept = append(kept, rest)
		}
		switch option {
		case "--memory", "--memory-swap", "--memory-reservation":
			if !(option == "--memory-swap" && value == "-1") {
				if _, ok := RAMBytes(value); !ok {
					return refuse(option, value, "invalid memory size")
				}
			}
		case "--cpus":
			if _, err := cpuMillis(value); err != nil {
				return refuse(option, value, err.Error())
			}
		case "--cpu-quota":
			quota, err := strconv.ParseInt(value, 10, 64)
			if err != nil || (quota != 0 && quota != -1 && quota < 1000) {
				return refuse(option, value, "invalid CPU quota")
			}
		case "--cpu-period":
			period, err := strconv.ParseInt(value, 10, 64)
			if err != nil || period < 1000 || period > 1000000 {
				return refuse(option, value, "CPU period must be 1000 to 1000000 microseconds")
			}
		}
		stated[option] = value
	}
	if len(stated) == 0 {
		return original, Limits{}, nil
	}
	var limits Limits
	if value, ok := stated["--cgroup-manager"]; ok {
		return refuse("--cgroup-manager", value, "cgroup management belongs to the runtime resource probe")
	}
	if value, ok := stated["--cgroup-conf"]; ok {
		return refuse("--cgroup-conf", value, "direct cgroup writes cannot coexist with platform-owned limits")
	}
	if value, ok := stated["--memory-reservation"]; ok {
		return refuse("--memory-reservation", value, "soft reservations have no equivalent typed limit")
	}
	if value, ok := stated["--cpus"]; ok {
		if _, quota := stated["--cpu-quota"]; quota {
			return refuse("--cpus", value, "mixed CPU count and quota require an explicit choice before conversion")
		}
		if _, period := stated["--cpu-period"]; period {
			return refuse("--cpus", value, "mixed CPU count and period require an explicit choice before conversion")
		}
		limits.CPUMillis, _ = cpuMillis(value)
	} else if value, ok := stated["--cpu-quota"]; ok {
		quota, _ := strconv.ParseInt(value, 10, 64)
		if quota <= 0 {
			limits.CPUMillis = -1
		} else {
			period := int64(100000)
			if value, ok := stated["--cpu-period"]; ok {
				period, _ = strconv.ParseInt(value, 10, 64)
			}
			amount := new(big.Rat).SetFrac(big.NewInt(quota), big.NewInt(period))
			amount.Mul(amount, big.NewRat(1000, 1))
			if !amount.IsInt() || !amount.Num().IsInt64() {
				return refuse("--cpu-quota", value, "quota cannot be expressed as whole millicores")
			}
			limits.CPUMillis = amount.Num().Int64()
			if limits.CPUMillis > math.MaxInt64/1000000 {
				return refuse("--cpu-quota", value, "quota exceeds the runtime CPU count range")
			}
		}
	} else if value, ok := stated["--cpu-period"]; ok {
		return refuse("--cpu-period", value, "a period without a quota has no equivalent typed limit")
	}
	if value, ok := stated["--memory"]; ok {
		limits.MemoryBytes, _ = RAMBytes(value)
		if limits.MemoryBytes == 0 {
			limits.MemoryBytes = -1
		}
	}
	if value, ok := stated["--memory-swap"]; ok {
		swap, valid := RAMBytes(value)
		if !valid || limits.MemoryBytes <= 0 || swap != limits.MemoryBytes {
			return refuse("--memory-swap", value, "only swap equal to a positive memory limit is representable")
		}
	}
	return kept, limits, nil
}

var cpuNumber = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)

func cpuMillis(value string) (int64, error) {
	if !cpuNumber.MatchString(value) {
		return 0, fmt.Errorf("invalid CPU count")
	}
	if _, err := strconv.ParseFloat(value, 64); err != nil {
		return 0, fmt.Errorf("CPU count exceeds the runtime range")
	}
	cpus, ok := new(big.Rat).SetString(value)
	if !ok || cpus.Sign() < 0 {
		return 0, fmt.Errorf("invalid CPU count")
	}
	if cpus.Sign() == 0 {
		return -1, nil
	}
	cpus.Mul(cpus, big.NewRat(1000, 1))
	if !cpus.IsInt() || !cpus.Num().IsInt64() {
		return 0, fmt.Errorf("CPU count cannot be expressed as whole millicores")
	}
	if cpus.Num().Int64() > math.MaxInt64/1000000 {
		return 0, fmt.Errorf("CPU count exceeds the runtime range")
	}
	return cpus.Num().Int64(), nil
}

// limitOption reads one token. option is the limit option it states ("" when
// none), value its inline value when hasValue, and rest what a combined short
// token keeps before -m (the -it of -itm).
func limitOption(token string) (option, value string, hasValue bool, rest string) {
	if strings.HasPrefix(token, "--") {
		name, inline, found := token, "", false
		if at := strings.IndexAny(token, "= \t"); at >= 0 {
			name, inline, found = token[:at], token[at+1:], true
		}
		if !options[name] {
			return "", "", false, ""
		}
		return name, strings.TrimSpace(inline), found, ""
	}
	if !strings.HasPrefix(token, "-") || len(token) < 2 {
		return "", "", false, ""
	}
	for i := 1; i < len(token); i++ {
		letter := token[i]
		if letter == 'm' {
			if i > 1 {
				rest = token[:i]
			}
			inline := strings.TrimSpace(token[i+1:])
			return "--memory", inline, inline != "", rest
		}
		if strings.IndexByte(shortValueLetters, letter) >= 0 || strings.IndexByte(shortBoolLetters, letter) < 0 {
			break
		}
	}
	return "", "", false, ""
}

// ramSize is the memory size docker run accepts (go-units RAMInBytes): a
// decimal number and an optional binary unit, k to p, case-insensitive,
// optionally followed by i and b.
var ramSize = regexp.MustCompile(`^(\d+(\.\d+)*) ?([kKmMgGtTpP])?[iI]?[bB]?$`)

// RAMBytes converts a memory size the way docker does.
func RAMBytes(value string) (int64, bool) {
	match := ramSize.FindStringSubmatch(value)
	if match == nil {
		return 0, false
	}
	size, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		return 0, false
	}
	shift := map[string]uint{"": 0, "k": 10, "m": 20, "g": 30, "t": 40, "p": 50}[strings.ToLower(match[3])]
	bytes := size * float64(uint64(1)<<shift)
	if bytes >= math.MaxInt64 {
		return 0, false
	}
	return int64(bytes), true
}

// LegacyLimits reads configured hard limits without rewriting the launch.
// Soft reservations and swap policy do not alter the memory hard limit; they
// are unrepresentable during migration but do not erase a recorded hard cap.
// Each resource is read independently: CPU precision outside whole millicores
// must not hide a known memory cap from the running instance's L1 budget.
func LegacyLimits(args []string) Limits {
	args = OptionArgs(args)
	if ValidateOptionSyntax(args) != nil {
		return Limits{}
	}
	var cpuArgs, memoryArgs []string
	for i := 0; i < len(args); i++ {
		token := strings.TrimSpace(args[i])
		if name := RuntimeContextName(token); name != "" {
			return Limits{}
		}
		option, _, _, rest := limitOption(token)
		if option == "--cgroup-conf" || option == "--cgroup-manager" {
			return Limits{}
		} // unified writes may override any cap
		end := i + 1
		if takes, _ := takesSeparateValue(token); takes && i+1 < len(args) {
			end++
		}
		switch option {
		case "--memory-swap", "--memory-reservation":
			// Neither changes the configured memory hard limit.
		case "--memory":
			memoryArgs = append(memoryArgs, args[i:end]...)
			if rest != "" {
				cpuArgs = append(cpuArgs, rest)
			}
		case "--cpus", "--cpu-quota", "--cpu-period":
			cpuArgs = append(cpuArgs, args[i:end]...)
		default:
			cpuArgs = append(cpuArgs, args[i:end]...)
			memoryArgs = append(memoryArgs, args[i:end]...)
		}
		i = end - 1
	}
	_, cpu, _ := Split(cpuArgs)
	_, memory, _ := Split(memoryArgs)
	return Limits{CPUMillis: cpu.CPUMillis, MemoryBytes: memory.MemoryBytes}
}
