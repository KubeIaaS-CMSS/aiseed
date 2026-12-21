package deploy

import (
	"encoding/json"
	"math"
	"math/big"
)

// LaunchHostMemoryNeed reads the immutable executable, including recognized
// manual commands. The KV tier is one shared allocation; CPU weight offload
// is stated per GPU worker, so every local worker contributes to its floor.
// Opaque commands contribute no facts the server can claim to know.
func LaunchHostMemoryNeed(engine string, launch ResolvedLaunch, workers int) (tier, offload int64) {
	args := normalizedFlags(LaunchEngineArgs(engine, launch))
	if _, supported := engineParams(engine)[paramKVOffloadingSize]; supported {
		if raw, ok := LaunchFlag(args, "--kv-offloading-size"); ok {
			tier = positiveBytes(raw, 1<<30)
		}
		if raw, ok := LaunchFlag(args, "--kv-transfer-config"); ok {
			var connector hostMemoryConnector
			if json.Unmarshal([]byte(unquoteArgument(raw)), &connector) == nil {
				tier = max(tier, connector.cpuBytes())
			}
		}
	}
	if _, supported := engineParams(engine)[paramCPUOffloadGB]; supported {
		if raw, ok := LaunchFlag(args, "--cpu-offload-gb"); ok {
			offload = multiplyHostBytes(positiveBytes(raw, 1<<30), max(workers, 1))
		}
	}
	return tier, offload
}

type hostMemoryConnector struct {
	Connector string `json:"kv_connector"`
	Extra     struct {
		CPUBytes   json.Number           `json:"cpu_bytes_to_use"`
		Connectors []hostMemoryConnector `json:"connectors"`
	} `json:"kv_connector_extra_config"`
}

func (c hostMemoryConnector) cpuBytes() int64 {
	switch c.Connector {
	case "OffloadingConnector":
		return positiveBytes(string(c.Extra.CPUBytes), 1)
	case "MultiConnector":
		var total int64
		for _, child := range c.Extra.Connectors {
			total = saturatingSum(total, child.cpuBytes())
		}
		return total
	}
	return 0
}

// LaunchLocalGPUWorkers prefers the actual assignment. Before allocation, or
// in an old snapshot lacking it, only concrete engine topology can supply it.
func LaunchLocalGPUWorkers(engine string, launch ResolvedLaunch, assigned, nodes int) int {
	if assigned > 0 {
		return assigned
	}
	args := LaunchEngineArgs(engine, launch)
	tp, _, _, err := topologyInteger(args, TPFlagsForEngine(engine)...)
	if err != nil {
		return 1
	}
	pp, _, _, err := topologyInteger(args, "--pipeline-parallel-size", "-pp")
	if err != nil {
		return 1
	}
	dp, _, _, err := topologyInteger(args, "--data-parallel-size", "-dp")
	if err != nil {
		return 1
	}
	count := multiplyHostBytes(multiplyHostBytes(int64(max(tp, 1)), max(pp, 1)), max(dp, 1))
	n := int64(max(nodes, 1))
	count = count/n + boolInt64(count%n != 0)
	if count > int64(math.MaxInt) {
		return math.MaxInt
	}
	return max(int(count), 1)
}
func boolInt64(v bool) int64 {
	if v {
		return 1
	}
	return 0
}

// positiveBytes rounds a positive configured budget up and saturates overflow;
// a large requirement must never wrap into a small or unlimited one.
func positiveBytes(raw string, scale int64) int64 {
	value, ok := new(big.Rat).SetString(unquoteArgument(raw))
	if !ok || value.Sign() <= 0 {
		return 0
	}
	value.Mul(value, big.NewRat(scale, 1))
	whole, remainder := new(big.Int), new(big.Int)
	whole.QuoRem(value.Num(), value.Denom(), remainder)
	if remainder.Sign() > 0 {
		whole.Add(whole, big.NewInt(1))
	}
	if !whole.IsInt64() {
		return math.MaxInt64
	}
	return whole.Int64()
}
func multiplyHostBytes(bytes int64, count int) int64 {
	if bytes <= 0 || count <= 0 {
		return 0
	}
	if bytes > math.MaxInt64/int64(count) {
		return math.MaxInt64
	}
	return bytes * int64(count)
}

// SnapshotHostMemoryNeed gets worker count from the actual assignment, or
// concrete argv for older snapshots. It never reads pending deployment fields.
func SnapshotHostMemoryNeed(engine string, launch ResolvedLaunch, indexes []int, nodes int) (tier, offload int64) {
	return LaunchHostMemoryNeed(engine, launch, LaunchLocalGPUWorkers(engine, launch, len(indexes), nodes))
}

// LaunchLocalModelWeightBytes accounts for independent DP copies and TP/PP
// sharding using the immutable command and the local assignment. Each model
// copy spans TP*PP GPU workers; assigned/(TP*PP) is the local model share.
// Opaque or symbolic topology falls back to the known multi-node share.
func LaunchLocalModelWeightBytes(engine string, launch ResolvedLaunch, weightBytes int64, workers, nodes int) int64 {
	if weightBytes <= 0 {
		return 0
	}
	args := LaunchEngineArgs(engine, launch)
	fallback := func() int64 { return weightBytes / int64(max(nodes, 1)) }
	if len(args) == 0 {
		return fallback()
	}
	tp, _, symbolic, err := topologyInteger(args, TPFlagsForEngine(engine)...)
	if err != nil || symbolic {
		return fallback()
	}
	pp, _, symbolic, err := topologyInteger(args, "--pipeline-parallel-size", "-pp")
	if err != nil || symbolic {
		return fallback()
	}
	numerator := new(big.Int).Mul(big.NewInt(weightBytes), big.NewInt(int64(max(workers, 1))))
	denominator := new(big.Int).Mul(big.NewInt(int64(max(tp, 1))), big.NewInt(int64(max(pp, 1))))
	whole, remainder := new(big.Int), new(big.Int)
	whole.QuoRem(numerator, denominator, remainder)
	if remainder.Sign() > 0 {
		whole.Add(whole, big.NewInt(1))
	}
	if !whole.IsInt64() {
		return math.MaxInt64
	}
	return whole.Int64()
}
