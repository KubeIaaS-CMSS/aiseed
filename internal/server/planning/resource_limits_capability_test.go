package planning

import (
	"testing"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/deploy"
	"aiseed.ai/aiseed/internal/server/scheduler"
	"aiseed.ai/aiseed/internal/server/store"
)

// A launch with container limits goes only to an agent that can enforce them
// (ADR 0095). An agent that says why it cannot is refused with
// that code and its runtime; an agent that says nothing predates the
// capability; a launch without limits needs nothing.
func TestALaunchWithLimitsNeedsAnAgentThatEnforcesThem(t *testing.T) {
	node := &store.Node{Name: "edge-1", UUID: "node-1", RuntimeDriver: "udocker"}
	limited := deploy.ResolvedLaunch{Resources: &proto.ContainerResources{MemoryBytes: 64 << 30, MemorySource: proto.ContainerResourceSourceSiteDefault}}
	current := []string{proto.CapManagedDirs}

	refusal := agentCapabilityRefusal(current, proto.ErrorResourceLimitsRuntimeUnsupported, node, limited)
	if refusal == nil || refusal.Code != scheduler.ReasonAgentCapabilityMissing || refusal.Params["capability"] != proto.CapLaunchResourceLimits ||
		refusal.Params["unavailable_code"] != proto.ErrorResourceLimitsRuntimeUnsupported || refusal.Params["runtime"] != "udocker" || refusal.Params["node"] != "edge-1" {
		t.Fatalf("refusal = %+v", refusal)
	}
	older := agentCapabilityRefusal([]string{}, "", node, limited)
	if older == nil || older.Params["capability"] != proto.CapLaunchResourceLimits {
		t.Fatalf("an agent that predates limits: refusal = %+v", older)
	}
	if _, coded := older.Params["unavailable_code"]; coded {
		t.Fatalf("an older agent's refusal claims a runtime reason: %+v", older.Params)
	}
	for name, test := range map[string]struct {
		caps   []string
		launch deploy.ResolvedLaunch
	}{
		"enforcing agent":     {append(current, proto.CapLaunchResourceLimits), limited},
		"agent not connected": {nil, limited},
		"launch has no limit": {current, deploy.ResolvedLaunch{}},
		"no limit, explicit":  {current, deploy.ResolvedLaunch{Resources: &proto.ContainerResources{MemorySource: proto.ContainerResourceSourceDeployment}}},
	} {
		if refusal := agentCapabilityRefusal(test.caps, proto.ErrorResourceLimitsRuntimeUnsupported, node, test.launch); refusal != nil {
			t.Fatalf("%s: refusal = %+v", name, refusal)
		}
	}
}
