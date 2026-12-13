package deploy

import (
	"errors"
	"math"
	"testing"

	"aiseed.ai/aiseed/internal/server/messages"
)

func TestContainerMemoryFloorUsesEffectivePerWorkerOffload(t *testing.T) {
	for _, tc := range []struct {
		name            string
		quick           LaunchConfig
		template, extra []string
		manual          string
		limit           int64
		want            bool
	}{
		{name: "two local workers", quick: LaunchConfig{CPUOffloadGB: 8}, limit: 12 << 30, want: true},
		{name: "exact local floor", quick: LaunchConfig{CPUOffloadGB: 8}, limit: 16 << 30},
		{name: "tier is counted once", quick: LaunchConfig{CPUOffloadGB: 8, KVOffloadingSize: 4}, limit: 20 << 30},
		{name: "tier adds to all workers", quick: LaunchConfig{CPUOffloadGB: 8, KVOffloadingSize: 4}, limit: 19 << 30, want: true},
		{name: "template flag", template: []string{"--cpu-offload-gb=8"}, limit: 12 << 30, want: true},
		{name: "user override is effective", quick: LaunchConfig{CPUOffloadGB: 8}, extra: []string{"--cpu-offload-gb", "4"}, limit: 8 << 30},
		{name: "recognized manual", manual: "exec vllm serve /model --tensor-parallel-size 2 --cpu-offload-gb 8", limit: 12 << 30, want: true},
		{name: "manual helper is not the engine", manual: "helper --cpu-offload-gb 100\nexec vllm serve /model --tensor-parallel-size 2", limit: 8 << 30},
		{name: "manual residual quick value is inactive", quick: LaunchConfig{CPUOffloadGB: 100}, manual: "exec vllm serve /model --tensor-parallel-size 2 --cpu-offload-gb 4", limit: 8 << 30},
		{name: "overflow cannot fit", extra: []string{"--cpu-offload-gb", "1e30"}, limit: math.MaxInt64, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			own := ContainerOverrides{}
			if tc.manual != "" {
				own.CommandMode = string(CommandManual)
				own.CmdDisplay = tc.manual
			}
			_, err := ResolveLaunch(ResolveLaunchInput{Engine: vLLMEngine{}, Params: Params{ModelPath: "/model", APIPort: 30000, AssignedGPUs: 2, TensorParallel: 2, Quick: tc.quick, TemplateArgs: tc.template, ExtraArgs: tc.extra}, ContainerOverrides: own, Resources: ResourceLayers{Deployment: ResourceLayer{MemoryBytes: tc.limit}}})
			var product *messages.ProductError
			if tc.want {
				if !errors.As(err, &product) || product.Code() != messages.ErrorContainerMemoryLimitBelowLaunchNeed {
					t.Fatalf("err=%v; expected memory floor refusal", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSnapshotMemoryReadsOneTierAndLocalCPUOffload(t *testing.T) {
	for _, tc := range []struct {
		name          string
		mode          CommandMode
		entry, args   []string
		tier, offload int64
	}{
		{name: "legacy argv", entry: []string{"vllm", "serve", "/model"}, args: []string{"--cpu-offload-gb=8", "--kv-offloading-size=4"}, tier: 4 << 30, offload: 16 << 30},
		{name: "manual disk connector", mode: CommandManual, entry: []string{"/bin/sh"}, args: []string{"-c", `exec vllm serve /model --cpu-offload-gb 8 --kv-transfer-config '{"kv_connector":"OffloadingConnector","kv_connector_extra_config":{"cpu_bytes_to_use":4294967296}}'`}, tier: 4 << 30, offload: 16 << 30},
		{name: "one native tier and its connector", mode: CommandEngine, args: []string{"--kv-offloading-size=4", "--kv-transfer-config", `{"kv_connector":"MultiConnector","kv_connector_extra_config":{"connectors":[{"kv_connector":"NixlConnector"},{"kv_connector":"OffloadingConnector","kv_connector_extra_config":{"cpu_bytes_to_use":4294967296}}]}}`}, tier: 4 << 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tier, offload := SnapshotHostMemoryNeed("vllm", ResolvedLaunch{CommandMode: string(tc.mode), Entrypoint: tc.entry, Argv: tc.args}, []int{0, 1}, 1)
			if tier != tc.tier || offload != tc.offload {
				t.Fatalf("tier=%d offload=%d, want %d %d", tier, offload, tc.tier, tc.offload)
			}
		})
	}
}

func TestL1BudgetCountsModelWeightsOnceAndIncludesLocalDPCopies(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		tp, pp, dp, workers, nodes int
		offload                    float64
		weights, limit             int64
		skip                       bool
	}{
		{name: "CPU weights are included in full model", tp: 1, workers: 1, offload: 8, weights: 32 << 30, limit: 36 << 30},
		{name: "two independent DP models", tp: 1, dp: 2, workers: 2, weights: 32 << 30, limit: 40 << 30, skip: true},
		{name: "DP models fit their complete budget", tp: 1, dp: 2, workers: 2, weights: 32 << 30, limit: 64 << 30},
		{name: "TP shard on one of two nodes", tp: 4, workers: 2, nodes: 2, weights: 32 << 30, limit: 20 << 30},
		{name: "pipeline shard", tp: 1, pp: 2, workers: 1, nodes: 2, weights: 32 << 30, limit: 20 << 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			launch, err := ResolveLaunch(ResolveLaunchInput{Engine: vLLMEngine{}, Params: Params{ModelPath: "/model", APIPort: 30000, AssignedGPUs: tc.workers, TensorParallel: tc.tp, PipelineParallel: max(tc.pp, 1), NNodes: max(tc.nodes, 1), Sleepable: true, Quick: LaunchConfig{CPUOffloadGB: tc.offload, DP: tc.dp}}, ModelWeightBytes: tc.weights, Resources: ResourceLayers{Deployment: ResourceLayer{MemoryBytes: tc.limit}}})
			if err != nil {
				t.Fatal(err)
			}
			if launch.SkipSleepPrewarm != tc.skip {
				t.Fatalf("skip=%v expected=%v argv=%v", launch.SkipSleepPrewarm, tc.skip, launch.Argv)
			}
		})
	}
}
