package store

import (
	"encoding/json"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
)

// The memory limit an instance was launched with is read from its launch
// snapshot, for the instance itself and for the instances a list of
// events names; an instance launched without one reads as none.
func TestInstanceMemoryLimitIsTheLaunchSnapshots(t *testing.T) {
	s := newTestStore(t)
	launch := func(uuid string, resources *proto.ContainerResources) *Instance {
		t.Helper()
		spec, err := json.Marshal(proto.InstanceDesiredState{ResolvedLaunch: proto.ResolvedLaunch{Resources: resources}})
		if err != nil {
			t.Fatal(err)
		}
		in, err := s.CreateInstance(&Instance{UUID: uuid, DeploymentID: 1, State: proto.InstFailed, DesiredStateJSON: string(spec)})
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	limited := launch("limited", &proto.ContainerResources{MemoryBytes: 8 << 30, MemorySource: proto.ContainerResourceSourceDeployment})
	cpuOnly := launch("cpu-only", &proto.ContainerResources{CPUMillis: 4000, CPUSource: proto.ContainerResourceSourceTemplate})
	unlimited := launch("unlimited", nil)
	if got := limited.MemoryLimit(); got != 8<<30 {
		t.Fatalf("limited.MemoryLimit() = %d", got)
	}
	if got := cpuOnly.MemoryLimit() + unlimited.MemoryLimit() + (&Instance{DesiredStateJSON: "{"}).MemoryLimit(); got != 0 {
		t.Fatalf("instances without a memory limit read %d", got)
	}
	got, err := s.InstanceMemoryLimits([]string{"limited", "cpu-only", "unlimited", "gone"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["limited"] != 8<<30 {
		t.Fatalf("InstanceMemoryLimits = %v", got)
	}
	if got, err := s.InstanceMemoryLimits(nil); err != nil || len(got) != 0 {
		t.Fatalf("no uuids: %v %v", got, err)
	}
}

func TestLegacyInstanceLimitsAreReadWithoutRewritingTheLaunch(t *testing.T) {
	st := newTestStore(t)
	const raw = `{"launch":{"docker_args":["--cpus=2.5","--memory=8g","--memory-swap=16g"]}}`
	for _, driver := range []string{"", "docker", "nerdctl", "host", "udocker", "runveil", "kube"} {
		observation := `{"runtime":"` + driver + `"}`
		in, err := st.CreateInstance(&Instance{UUID: "legacy-" + driver, DeploymentID: 1, State: proto.InstFailed, DesiredStateJSON: raw, RuntimeObservation: observation})
		if err != nil {
			t.Fatal(err)
		}
		ignored := driver == "host" || driver == "udocker" || driver == "runveil" || driver == "kube"
		if ignored {
			if in.MemoryLimit() != 0 || in.ContainerResourceLimits() != nil {
				t.Fatalf("%s claims ignored legacy limits", driver)
			}
			continue
		}
		if in.MemoryLimit() != 8<<30 {
			t.Fatalf("%s memory=%d", driver, in.MemoryLimit())
		}
		limits := in.ContainerResourceLimits()
		if limits == nil || limits.CPUMillis != 2500 || limits.MemorySource != proto.ContainerResourceSourceLegacyDockerArgs {
			t.Fatalf("%s resources=%+v", driver, limits)
		}
		desired, err := in.DesiredState()
		if err != nil || desired.Resources != nil || in.DesiredStateJSON != raw {
			t.Fatalf("read rewrote legacy launch: %v %+v", err, desired)
		}
		byUUID, err := st.InstanceMemoryLimits([]string{in.UUID})
		if err != nil || byUUID[in.UUID] != 8<<30 {
			t.Fatalf("legacy event read=%v %v", byUUID, err)
		}
	}
}

func TestLegacyMemoryLimitSurvivesAnUnrepresentableCPUCount(t *testing.T) {
	in := &Instance{DesiredStateJSON: `{"launch":{"docker_args":["--cpus=1.0001","--memory=8g"]}}`, RuntimeObservation: `{"runtime":"docker"}`}
	if got := in.MemoryLimit(); got != 8<<30 {
		t.Fatalf("memory limit = %d, want %d", got, int64(8<<30))
	}
	resources := in.ContainerResourceLimits()
	if resources == nil || resources.CPUMillis != 0 || resources.MemorySource != proto.ContainerResourceSourceLegacyDockerArgs {
		t.Fatalf("legacy configured resources = %+v", resources)
	}
}
