package dockerlimits

import (
	"slices"
	"testing"
)

// Sizes are converted the way docker run converts them (go-units
// RAMInBytes, which the daemon uses for --memory); the cases are its own.
func TestRAMBytesMatchesDocker(t *testing.T) {
	for value, want := range map[string]int64{
		"32": 32, "32b": 32, "32B": 32, "32k": 32 << 10, "32K": 32 << 10, "32kb": 32 << 10, "32Kb": 32 << 10,
		"32Mb": 32 << 20, "32Gb": 32 << 30, "32Tb": 32 << 40, "32Pb": 32 << 50, "32PB": 32 << 50, "32P": 32 << 50,
		"32.3": 32, "1.5g": 1610612736, "32 mb": 32 << 20, "32GiB": 32 << 30,
	} {
		if got, ok := RAMBytes(value); !ok || got != want {
			t.Errorf("%q = %d %v, want %d", value, got, ok, want)
		}
	}
	for _, value := range []string{"", "hello", "-32", " 32 ", "32m b", "32bm"} {
		if got, ok := RAMBytes(value); ok {
			t.Errorf("%q = %d, want refused", value, got)
		}
	}
}

// Representable legacy options preserve both their value and inheritance intent.
func TestSplitReadsTheLimitsAsDockerDoes(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args, kept []string
		limits     Limits
	}{
		{"none", []string{"--ipc=host"}, []string{"--ipc=host"}, Limits{}},
		{"separate", []string{"--cpus", "2.5", "--memory", "64g"}, []string{}, Limits{2500, 64 << 30}},
		{"inline", []string{"--cpus=0.5", "--ulimit", "memlock=-1", "--memory=512m"}, []string{"--ulimit", "memlock=-1"}, Limits{500, 512 << 20}},
		{"rows", []string{"--cpus 4", "--memory 8g"}, []string{}, Limits{4000, 8 << 30}},
		{"last value", []string{"-m1g", "-m2g"}, []string{}, Limits{0, 2 << 30}},
		{"short bundle", []string{"-itm", "16g"}, []string{"-it"}, Limits{0, 16 << 30}},
		{"user option", []string{"-um"}, []string{"-um"}, Limits{}},
		{"quota", []string{"--cpu-quota=150000", "--cpu-period", "50000"}, []string{}, Limits{3000, 0}},
		{"default period", []string{"--cpu-quota", "250000"}, []string{}, Limits{2500, 0}},
		{"equal swap", []string{"--memory=8g", "--memory-swap=8g"}, []string{}, Limits{0, 8 << 30}},
		{"unlimited", []string{"--cpus=0", "--memory=0"}, []string{}, Limits{-1, -1}},
		{"unlimited quota", []string{"--cpu-quota=-1"}, []string{}, Limits{-1, 0}},
		{"zero quota", []string{"--cpu-quota=0"}, []string{}, Limits{-1, 0}},
	} {
		kept, limits, err := Split(tc.args)
		if err != nil || !slices.Equal(kept, tc.kept) || limits != tc.limits {
			t.Errorf("%s: kept=%q limits=%+v err=%v", tc.name, kept, limits, err)
		}
	}
}

func TestSplitRejectsLossyOrInvalidLimits(t *testing.T) {
	for _, args := range [][]string{
		{"--cpu-period=50000"}, {"--cpus=4", "--cpu-quota=200000"}, {"--cpus=4", "--cpu-period=100000"},
		{"--memory-reservation=8g"}, {"--memory-swap=-1"}, {"--memory=8g", "--memory-swap=16g"},
		{"--memory=lots"}, {"--memory=lots", "--memory=8g"}, {"--cpus=-1"}, {"--cpus=NaN"}, {"--cpus=0.0001"},
		{"--cpu-quota=1001"}, {"--cpu-quota=-2"}, {"--cpu-quota=100000", "--cpu-period=999"}, {"--memory"},
	} {
		kept, limits, err := Split(args)
		if err == nil || !slices.Equal(kept, args) || limits != (Limits{}) {
			t.Errorf("%v: kept=%v limits=%+v err=%v; expected unchanged and refused", args, kept, limits, err)
		}
	}
}

func TestSplitKeepsResourceLookingOptionValues(t *testing.T) {
	for _, args := range [][]string{
		{"--label", "--cpus=2"}, {"--label", "--memory=8g", "--cpus=2"},
		{"--label --memory=8g", "--cpus=2"},
		{"-l", "--cpus=2"}, {"-il", "--memory=8g"}, {"-l--cpus=2"}, {"-itl--cpus=2"},
		{"--label=--memory=8g"}, {"--label --cpus=2"}, {"--hostname", "--cpus=2"},
	} {
		kept, limits, err := Split(args)
		want := Limits{}
		expected := args
		if len(args) == 3 {
			want.CPUMillis = 2000
			expected = args[:2]
		}
		if len(args) == 2 && args[0] == "--label --memory=8g" {
			want.CPUMillis = 2000
			expected = []string{"--label", "--memory=8g"}
		}
		if err != nil || !slices.Equal(kept, expected) || limits != want {
			t.Errorf("%v became kept=%v limits=%+v err=%v", args, kept, limits, err)
		}
	}
	for _, value := range []string{"1/2", "0x1p-1", "NaN", "Inf"} {
		if _, _, err := Split([]string{"--cpus=" + value}); err == nil {
			t.Errorf("non-Docker CPU syntax accepted: %s", value)
		}
	}
	if _, limits, err := Split([]string{"--cpus=5e-1"}); err != nil || limits.CPUMillis != 500 {
		t.Fatalf("decimal exponent: %+v %v", limits, err)
	}
}

func TestSplitRefusesCgroupWritesAndOptionTerminators(t *testing.T) {
	for _, args := range [][]string{{"--cgroup-conf=memory.max=max"}, {"--cgroup-conf", "cpu.max=max"}, {"--cgroup-conf memory.swap.max=max"}, {"--", "alpine:3"}, {"alpine:3"}} {
		kept, _, err := Split(args)
		if err == nil || !slices.Equal(kept, args) {
			t.Errorf("%v: kept=%v err=%v", args, kept, err)
		}
	}
}

func TestOptionArgsPreserveConsumedRowsAndAreIdempotent(t *testing.T) {
	for _, args := range [][]string{
		{"--label", "--label --privileged"}, {"-itl", "--label --memory=8g"},
		{"--label x=y", "--memory 8g"}, {"-it --privileged"}, {"-lfoo bar"},
		{"--label", "  literal payload  ", "--cpus=2"},
	} {
		argv := OptionArgs(args)
		if again := OptionArgs(argv); !slices.Equal(argv, again) {
			t.Errorf("argv %q changed to %q", argv, again)
		}
		kept, _, err := Split(args)
		if err == nil && ValidateOptionSyntax(kept) != nil {
			t.Errorf("converted argv invalid: %q", kept)
		}
	}
}

func TestRuntimeContextCannotOverrideTheResourceProbe(t *testing.T) {
	for _, args := range [][]string{
		{"--cgroup-manager=none"}, {"--host=unix:///other.sock"}, {"-H", "/other.sock"},
		{"-a", "/other.sock"}, {"-ita/other.sock"},
		{"-itH/other.sock"}, {"-n", "other"}, {"-itnother"}, {"--namespace other"},
		{"--address=/other.sock"}, {"--data-root=/other"}, {"--snapshotter=other"},
		{"--storage-driver=other"}, {"--context=other"}, {"--config=/other"},
		{"--cni-path=/other"}, {"--cni-netconfpath=/other"}, {"--cdi-spec-dirs=/other"},
	} {
		original := append([]string{}, args...)
		kept, _, err := Split(args)
		if err == nil || !slices.Equal(kept, original) {
			t.Errorf("runtime override migrated: args=%q kept=%q err=%v", args, kept, err)
		}
		if limits := LegacyLimits(append(args, "--memory=8g")); limits != (Limits{}) {
			t.Errorf("runtime override reported enforceable: %q %+v", args, limits)
		}
	}
}

func TestLegacyHardLimitsAreReadIndependently(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want Limits
	}{
		{[]string{"--cpus=1.0001", "--memory=8g"}, Limits{MemoryBytes: 8 << 30}},
		{[]string{"--cpu-quota=1001", "--memory=8g"}, Limits{MemoryBytes: 8 << 30}},
		{[]string{"--cpu-period=50000", "-itm8g"}, Limits{MemoryBytes: 8 << 30}},
		{[]string{"--cpus=2", "--memory=lots"}, Limits{CPUMillis: 2000}},
		{[]string{"--label", "--memory=8g", "--cpus=1.0001"}, Limits{}},
		{[]string{"--unknown", "--memory=8g", "--cpus=1.0001"}, Limits{}},
	} {
		if got := LegacyLimits(tc.args); got != tc.want {
			t.Errorf("%q: got %+v, want %+v", tc.args, got, tc.want)
		}
		if _, _, err := Split(tc.args); err == nil {
			t.Errorf("legacy read weakened migration for %q", tc.args)
		}
	}
}
