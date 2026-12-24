package engine

import (
	"log/slog"
	"maps"
	"testing"

	"aiseed.ai/aiseed/internal/agent/gpu"
	"aiseed.ai/aiseed/internal/agent/runtime"
)

// The non-empty off values of the vendor's device switches and platform-owned
// keys travel in the grant, which the driver renders, and never in the
// workload's environment: the workload's env stays what the server planned, so
// a launch does not drift from its desired state (ADR 0095 decision 8). A key
// the workload states keeps its value. Ascend's platform keys have no off value
// because Ascend Docker Runtime rejects empty hook parameters.
func TestAGrantedLaunchCarriesTheOffValuesInTheGrant(t *testing.T) {
	nvidiaOff := map[string]string{"NVIDIA_GDS": "disabled", "NVIDIA_MOFED": "disabled", "NVIDIA_NVSWITCH": "disabled", "NVIDIA_GDRCOPY": "disabled", "NVIDIA_IMEX_CHANNELS": "void"}
	for _, tc := range []struct {
		name   string
		prober gpu.Prober
		driver string
		off    map[string]string
		absent []string
	}{
		{"nvidia-docker", &gpu.SMIProber{}, "docker", nvidiaOff, nil},
		{"nvidia-nerdctl", &gpu.SMIProber{}, "nerdctl", nvidiaOff, nil},
		{"ascend-docker", &gpu.AscendProber{}, "docker", nil, []string{"ASCEND_VNPU_SPECS", "ASCEND_RUNTIME_OPTIONS"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := NewWithProber(&headlessTestDriver{name: tc.driver}, nil, slog.Default(), t.TempDir(), tc.prober)
			own := map[string]string{"USER_SETTING": "kept", "NVIDIA_MOFED": "enabled"}
			ws := runtime.WorkloadSpec{Env: maps.Clone(own)}
			if err := e.applyDeviceInjectionForLaunch(t.Context(), &ws, []int{3, 7}, runtime.TargetNamed(tc.driver), 1); err != nil {
				t.Fatal(err)
			}
			for key := range tc.off {
				if value, ok := ws.Env[key]; ok && value != own[key] {
					t.Fatalf("workload env %s=%q: the off value was written into the workload", key, value)
				}
			}
			if !maps.Equal(ws.Grant.OffEnv, tc.off) {
				t.Fatalf("grant off values %v, want %v", ws.Grant.OffEnv, tc.off)
			}
			rendered := ws.DockerRunEnv()
			for key, value := range tc.off {
				want := value
				if stated, ok := own[key]; ok {
					want = stated
				}
				if rendered[key] != want {
					t.Fatalf("rendered %s=%q, want %q", key, rendered[key], want)
				}
			}
			for _, key := range tc.absent {
				if value, ok := rendered[key]; ok {
					t.Fatalf("rendered %s=%q, want the key to be absent", key, value)
				}
			}
		})
	}
}

// No selected card means no toolkit card, even on a host whose default
// runtime reads an image's NVIDIA_VISIBLE_DEVICES=all.
func TestAnUngrantedToolkitLaunchCannotSelectCardsThroughEnv(t *testing.T) {
	e := NewWithProber(&headlessTestDriver{name: "docker"}, nil, slog.Default(), t.TempDir(), &gpu.SMIProber{})
	ws := runtime.WorkloadSpec{Env: map[string]string{"NVIDIA_VISIBLE_DEVICES": "all"}}
	if err := e.applyDeviceInjectionForLaunch(t.Context(), &ws, nil, runtime.TargetNamed("docker"), 1); err != nil {
		t.Fatal(err)
	}
	if !ws.Grant.ToolkitNode || ws.DockerRunEnv()["NVIDIA_VISIBLE_DEVICES"] != "void" {
		t.Fatalf("ungranted toolkit: %+v env=%v", ws.Grant, ws.DockerRunEnv())
	}
	if ws.Env["NVIDIA_VISIBLE_DEVICES"] != "all" {
		t.Fatal("desired workload env was modified")
	}
}
