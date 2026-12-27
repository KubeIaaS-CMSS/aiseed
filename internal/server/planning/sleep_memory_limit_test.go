package planning

import (
	"encoding/json"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/deploy"
	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/server/yieldpolicy"
)

const gibibyte = int64(1) << 30

// limitedInstance is an awake instance launched with memoryLimit (0 none).
func limitedInstance(uuid string, memoryLimit int64, nnodes int) store.Instance {
	desired := proto.InstanceDesiredState{UUID: uuid, DesiredState: "running", Sleepable: true}
	if memoryLimit > 0 {
		desired.Resources = &proto.ContainerResources{MemoryBytes: memoryLimit, MemorySource: proto.ContainerResourceSourceDeployment}
	}
	raw, _ := json.Marshal(desired)
	return store.Instance{UUID: uuid, State: proto.InstRunning, NNodes: nnodes, DesiredStateJSON: string(raw)}
}

// An L1 sleep is refused when the weights it moves into the engine's host
// memory, the CPU KV tier it already holds and the engine process's own
// memory exceed the container memory limit; each rank holds its own share of
// the weights and tier and its own process; an instance with no limit, asleep,
// filling no replica, or already holding an L1 buffer is not refused. No
// store is opened.
func TestL1MemoryLimitRefusal(t *testing.T) {
	node := func(in *store.Instance) string { return "node-of-" + in.UUID }
	asleep := limitedInstance("asleep", 8*gibibyte, 1)
	asleep.SleepLevel = 1
	held := limitedInstance("held", 8*gibibyte, 1)
	held.L1HostBufferHeld = true
	failed := limitedInstance("failed", 8*gibibyte, 1)
	failed.State = proto.InstFailed
	for _, tc := range []struct {
		name                   string
		weights, tier, process int64
		named                  []store.Instance
		want                   map[string]any
	}{
		{"weights and tier fit", 16 * gibibyte, 8 * gibibyte, 0, []store.Instance{limitedInstance("a", 32*gibibyte, 1)}, nil},
		{"exactly at the limit", 24 * gibibyte, 8 * gibibyte, 0, []store.Instance{limitedInstance("a", 32*gibibyte, 1)}, nil},
		{"tier tips it over", 24 * gibibyte, 9 * gibibyte, 0, []store.Instance{limitedInstance("a", 32*gibibyte, 1)},
			map[string]any{"node": "node-of-a", "limit_gib": "32.0", "need_gib": "33.0"}},
		{"the process tips it over", 24 * gibibyte, 6 * gibibyte, 3 * gibibyte, []store.Instance{limitedInstance("a", 32*gibibyte, 1)},
			map[string]any{"node": "node-of-a", "limit_gib": "32.0", "need_gib": "33.0"}},
		{"the second instance is the one", 16 * gibibyte, 0, 0, []store.Instance{limitedInstance("roomy", 32*gibibyte, 1), limitedInstance("tight", 8*gibibyte, 1)},
			map[string]any{"node": "node-of-tight", "limit_gib": "8.0", "need_gib": "16.0"}},
		{"two ranks hold half each", 48 * gibibyte, 8 * gibibyte, 0, []store.Instance{limitedInstance("rank", 28*gibibyte, 2)}, nil},
		{"each rank holds its whole process", 48 * gibibyte, 8 * gibibyte, 1 * gibibyte, []store.Instance{limitedInstance("rank", 28*gibibyte, 2)},
			map[string]any{"node": "node-of-rank", "limit_gib": "28.0", "need_gib": "29.0"}},
		{"no limit", 400 * gibibyte, 0, 0, []store.Instance{limitedInstance("free", 0, 1)}, nil},
		{"asleep, held, failed", 400 * gibibyte, 0, 0, []store.Instance{asleep, held, failed}, nil},
		{"unknown weights", 0, 64 * gibibyte, 0, []store.Instance{limitedInstance("a", 8*gibibyte, 1)}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := L1MemoryLimitRefusal("vllm", tc.weights, tc.tier, tc.process, tc.named, node)
			if tc.want == nil {
				if got != nil {
					t.Fatalf("refused: %+v", got)
				}
				return
			}
			if got == nil || got.Code != messages.ErrorSleepMemoryLimitInsufficient {
				t.Fatalf("refusal = %+v, want %s", got, messages.ErrorSleepMemoryLimitInsufficient)
			}
			for key, value := range tc.want {
				if got.Params[key] != value {
					t.Errorf("params[%s] = %v, want %v (all %v)", key, got.Params[key], value, got.Params)
				}
			}
		})
	}
}

// Through ResolveSleepLevel on a stored deployment: an instance launched
// under a limit its model's weights and its CPU KV tier do not fit falls back
// to L2 when the level is auto and is refused when L1 is asked for; the tier
// counts only when the engine's own command runs (a manual command does not
// carry it), and a roomy host does not lift the refusal.
func TestResolveSleepLevelHonoursTheMemoryLimit(t *testing.T) {
	st, _, dep := residueFixture(t, 20*gibibyte, "bfloat16")
	limit := 24 * gibibyte
	desired := proto.InstanceDesiredState{UUID: "residue-1", DesiredState: "running", Sleepable: true}
	desired.Resources = &proto.ContainerResources{MemoryBytes: limit, MemorySource: proto.ContainerResourceSourceDeployment}
	raw, _ := json.Marshal(desired)
	if err := st.DB().Model(&store.Instance{}).Where("uuid = ?", "residue-1").Update("spec", string(raw)).Error; err != nil {
		t.Fatal(err)
	}
	roomy := func(string) (int64, int64, bool) { return 500 * gibibyte, 1024 * gibibyte, true }
	resolve := func(t *testing.T, quick, overrides string, pref string) (int, *SleepRefusal) {
		t.Helper()
		if err := st.DB().Model(&store.Deployment{TenantID: 1}).Where("id = ?", dep.ID).Updates(map[string]any{"quick_params": quick, "container_overrides": overrides}).Error; err != nil {
			t.Fatal(err)
		}
		fresh, err := st.GetDeployment(dep.ID)
		if err != nil {
			t.Fatal(err)
		}
		// This case starts a new executable generation before ordering sleep.
		// A separate regression below keeps the actual snapshot unchanged.
		var config deploy.LaunchConfig
		if err := json.Unmarshal([]byte(quick), &config); err != nil {
			t.Fatal(err)
		}
		own, err := deploy.DecodeContainerOverrides([]byte(overrides))
		if err != nil {
			t.Fatal(err)
		}
		engine, _ := deploy.SelectEngine("vllm")
		actual, err := deploy.ResolveLaunch(deploy.ResolveLaunchInput{Engine: engine, Params: deploy.Params{ModelPath: "/model", APIPort: 30000, AssignedGPUs: 1, TensorParallel: 1, Quick: config}, ContainerOverrides: own, Resources: deploy.ResourceLayers{Deployment: deploy.ResourceLayer{MemoryBytes: limit}}})
		if err != nil {
			t.Fatal(err)
		}
		desired.ResolvedLaunch = actual
		desired.Engine = "vllm"
		raw, _ := json.Marshal(desired)
		if err := st.DB().Model(&store.Instance{}).Where("uuid = ?", "residue-1").Update("spec", string(raw)).Error; err != nil {
			t.Fatal(err)
		}
		insts, err := st.InstancesForDeployment(dep.ID)
		if err != nil {
			t.Fatal(err)
		}
		return ResolveSleepLevel(st, fresh, insts, pref, roomy)
	}
	// 20 GiB of weights fit a 24 GiB limit on their own.
	if level, refusal := resolve(t, `{}`, ``, yieldpolicy.LevelL1); level != proto.SleepLevelL1 || refusal != nil {
		t.Fatalf("no tier: level %d refusal %+v", level, refusal)
	}
	// An 8 GiB CPU KV tier on top does not.
	tier := `{"kv_offloading_size":8}`
	if level, refusal := resolve(t, tier, ``, yieldpolicy.LevelAuto); level != proto.SleepLevelL2 || refusal != nil {
		t.Fatalf("auto with tier: level %d refusal %+v, want L2", level, refusal)
	}
	level, refusal := resolve(t, tier, ``, yieldpolicy.LevelL1)
	if level != 0 || refusal == nil || refusal.Code != messages.ErrorSleepMemoryLimitInsufficient || refusal.Params["need_gib"] != "28.0" || refusal.Params["limit_gib"] != "24.0" || refusal.Params["node"] == "" {
		t.Fatalf("l1 with tier: level %d refusal %+v", level, refusal)
	}
	// A manual command does not run the engine's tier.
	if level, refusal := resolve(t, tier, `{"command_mode":"manual","cmd_display":"python serve.py"}`, yieldpolicy.LevelL1); level != proto.SleepLevelL1 || refusal != nil {
		t.Fatalf("manual command: level %d refusal %+v", level, refusal)
	}
	if level, refusal := resolve(t, tier, ``, yieldpolicy.LevelL2); level != proto.SleepLevelL2 || refusal != nil {
		t.Fatalf("l2: level %d refusal %+v", level, refusal)
	}
}

type snapshotSleepReads struct{ weights int64 }

func (r snapshotSleepReads) GetModel(uint) (*store.Model, error) {
	return &store.Model{WeightBytes: r.weights}, nil
}
func (snapshotSleepReads) NodeByID(uint) (*store.Node, error) {
	return &store.Node{Name: "actual-node"}, nil
}

func TestL1MemoryLimitUsesCapturedLaunchAfterPendingEdits(t *testing.T) {
	for _, tc := range []struct {
		name, actualArgs, pending, captured string
		workers, nodes                      int
		limit                               int64
		refuse                              bool
	}{
		{name: "tier removed pending", actualArgs: "--kv-offloading-size 8", pending: `{}`, limit: 12 << 30, refuse: true},
		{name: "tier added pending", pending: `{"kv_offloading_size":8}`, limit: 12 << 30},
		{name: "offload per local GPU", actualArgs: "--cpu-offload-gb 8", workers: 2, limit: 12 << 30, refuse: true},
		{name: "each node holds its actual tier", actualArgs: "--kv-offloading-size 8", nodes: 2, limit: 10 << 30, refuse: true},
		{name: "captured weight estimate", captured: `{"breakdown":{"weight_bytes":21474836480}}`, limit: 12 << 30, refuse: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args, err := deploy.ParseArgsText(tc.actualArgs)
			if tc.nodes > 1 {
				args = append(args, "--tensor-parallel-size", "2")
			}
			if err != nil {
				t.Fatal(err)
			}
			actual := proto.InstanceDesiredState{UUID: "running", Engine: "vllm", NNodes: max(tc.nodes, 1), ResolvedLaunch: proto.ResolvedLaunch{CommandMode: string(deploy.CommandEngine), Entrypoint: []string{"vllm", "serve", "/model"}, Argv: args, Resources: &proto.ContainerResources{MemoryBytes: tc.limit}}}
			for i := 0; i < max(tc.workers, 1); i++ {
				actual.GPUIndexes = append(actual.GPUIndexes, i)
			}
			raw, _ := json.Marshal(actual)
			in := store.Instance{UUID: actual.UUID, State: proto.InstRunning, NNodes: actual.NNodes, DesiredStateJSON: string(raw), ScheduleExpl: tc.captured}
			pending := &store.Deployment{TenantID: 1, Engine: "vllm", QuickParams: tc.pending, ContainerOverrides: `{"command_mode":"manual","cmd_display":"exec vllm serve /model"}`}
			got := l1MemoryLimitRefusal(snapshotSleepReads{weights: 8 << 30}, pending, []store.Instance{in})
			if (got != nil) != tc.refuse {
				t.Fatalf("refusal=%+v expected=%v", got, tc.refuse)
			}
		})
	}
}

func TestL1LegacyRawMemoryLimitStillBoundsTheRunningInstance(t *testing.T) {
	const raw = `{"engine":"vllm","launch":{"entrypoint":["vllm","serve","/model"],"docker_args":["--memory=8g"]}}`
	in := store.Instance{UUID: "legacy", State: proto.InstRunning, DesiredStateJSON: raw}
	dep := &store.Deployment{TenantID: 1, Engine: "vllm"}
	if got := l1MemoryLimitRefusal(snapshotSleepReads{weights: 16 << 30}, dep, []store.Instance{in}); got == nil {
		t.Fatal("legacy raw cap omitted from L1 check")
	}
	in.RuntimeObservation = `{"runtime":"host"}`
	if got := l1MemoryLimitRefusal(snapshotSleepReads{weights: 16 << 30}, dep, []store.Instance{in}); got != nil {
		t.Fatal("host runtime treated ignored docker args as enforced limits")
	}
}
