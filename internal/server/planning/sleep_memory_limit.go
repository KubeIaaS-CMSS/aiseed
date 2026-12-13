package planning

import (
	"encoding/json"
	"fmt"
	"math"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/deploy"
	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/internal/server/store"
)

// L1MemoryLimitRefusal checks each running container's captured executable,
// GPU assignment and weight estimate. The KV tier counts once per container,
// CPU offload once per local GPU worker, and weights are shared across nodes.
// The numeric inputs supply only legacy facts when a snapshot has no concrete
// executable; they must never be derived from a pending deployment edit.
// Already sleeping instances, retained failures and held L1 buffers need no
// additional allocation. node is read only to explain a refusal.
func L1MemoryLimitRefusal(engineName string, weightBytes, tierBytes, processBytes int64, named []store.Instance, node func(*store.Instance) string) *SleepRefusal {
	for i := range named {
		in := &named[i]
		if in.SleepLevel > 0 || !proto.InstanceFillsReplica(in.State) || in.L1HostBufferHeld {
			continue
		}
		limit := in.MemoryLimit()
		if limit <= 0 {
			continue
		}
		weights := weightBytes
		if captured := ReadScheduleRecord(in.ScheduleExpl).Breakdown.WeightBytes; captured > 0 {
			weights = captured
		}
		if weights <= 0 {
			continue
		}
		need := deploy.L1SleepHostNeedBytes(weights, tierBytes, processBytes, in.NNodes)
		if actual, err := in.DesiredState(); err == nil {
			engine := actual.Engine
			if engine == "" {
				engine = engineName
			}
			if len(deploy.LaunchEngineArgs(engine, actual.ResolvedLaunch)) > 0 {
				indexes := actual.GPUIndexes
				if len(indexes) == 0 {
					_ = json.Unmarshal([]byte(in.GPUIndexes), &indexes)
				}
				nodes := actual.NNodes
				if nodes <= 0 {
					nodes = in.NNodes
				}
				workers := deploy.LaunchLocalGPUWorkers(engine, actual.ResolvedLaunch, len(indexes), nodes)
				tier, offload := deploy.LaunchHostMemoryNeed(engine, actual.ResolvedLaunch, workers)
				localWeights := deploy.LaunchLocalModelWeightBytes(engine, actual.ResolvedLaunch, weights, workers, nodes)
				need = deploy.L1ContainerHostNeedBytes(localWeights, tier, offload, deploy.EngineProcessHostBytes(engine))
			}
		}
		if need == math.MaxInt64 || need > limit {
			return &SleepRefusal{Code: messages.ErrorSleepMemoryLimitInsufficient, Params: map[string]any{
				"node":      node(in),
				"limit_gib": fmt.Sprintf("%.1f", float64(limit)/(1<<30)),
				"need_gib":  fmt.Sprintf("%.1f", float64(need)/(1<<30)),
			}}
		}
	}
	return nil
}
