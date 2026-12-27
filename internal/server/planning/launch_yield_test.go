package planning

import (
	"encoding/json"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/deploy"
	"aiseed.ai/aiseed/internal/server/scheduler"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/server/yieldpolicy"
)

// A launch that does not fit fits once the awake instances of deployments
// that share its cards would sleep: launchYield names them, and only for a
// newcomer that shares with them.
func TestALaunchWaitsForTheDeploymentsThatShareItsCards(t *testing.T) {
	st, err := store.Open("file:planning_launch_yield_"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	node, err := st.RegisterNode("yield-node", store.HashToken("token"), "yield-node")
	if err != nil {
		t.Fatal(err)
	}
	node.GPUs = []store.GPU{{Index: 0, UUID: "gpu-0", Vendor: "nvidia", ArchID: "sm_80", ComputeCapability: "8.0", MemoryTotal: 16 << 30}}
	mk := func(name, yield string) *store.Deployment {
		t.Helper()
		dep := &store.Deployment{TenantID: 1, Name: name, ModelID: 1, NodeID: node.ID, ServedName: name, Engine: "vllm", Sleepable: true, State: "active"}
		dep.TenantID = planningTestTenant(t, st)
		p, _ := yieldpolicy.Parse(yield, yieldpolicy.Overrides{})
		dep.SetPolicy(p)
		created, err := st.CreateDeployment(dep)
		if err != nil {
			t.Fatal(err)
		}
		return created
	}
	batch := mk("batch", yieldpolicy.Anytime)
	if _, err := st.CreateInstance(&store.Instance{UUID: "batch-1", DeploymentID: batch.ID, NodeID: node.ID, State: "running", GPUIndexes: "[0]", DesiredStateJSON: sleepSpec("batch-1", 0)}); err != nil {
		t.Fatal(err)
	}
	req := scheduler.Request{WeightBytes: 8 << 30, HeadCount: 8, GPUMemUtil: deploy.DefaultGPUMemUtil("vllm")}
	plan := func(policy string) *LaunchYield {
		t.Helper()
		view := ledgerView{reserved: reservedAgainst(st, policy)}
		if scheduler.Schedule(req, nodeSnapshot(st, node, true, "", view)).OK {
			t.Fatal("the card is free with batch awake on it")
		}
		return launchYield(st, node, nodeInstances(t, st, node), 0, 0, policy, req, true, "", view)
	}

	yield := plan(yieldpolicy.Idle)
	if yield == nil || len(yield.Holders) != 1 || yield.Holders[0].Instance != "batch-1" || yield.Holders[0].Deployment != "batch" ||
		yield.NodeID != node.ID || len(yield.GPUIndexes) != 1 || yield.GPUIndexes[0] != 0 {
		t.Fatalf("idle newcomer = %+v, want it to wait for batch on card 0", yield)
	}
	if got := yield.HolderInstances(); len(got) != 1 || got[0] != "batch-1" {
		t.Fatalf("holder instances = %v", got)
	}
	// The params are for display: what it waits for is the typed yield.
	reason := YieldRefusal(node, yieldpolicy.Policy{Yield: yieldpolicy.Idle}, yield)
	if reason.Code != scheduler.ReasonWaitingForYield || jsonText(t, reason.Params) != `{"holders":[{"at_once":true,"deployment":"batch"}],"instances":["batch-1"],"node":"yield-node"}` {
		t.Fatalf("refusal = %s %s", reason.Code, jsonText(t, reason.Params))
	}
	// The plan's own refusal is the same one, and the wait it carries.
	launch := LaunchPlan{Output: Output{Yield: yield}}
	if got := launch.Output.Refusal(node, yieldpolicy.Policy{Yield: yieldpolicy.Idle}); jsonText(t, got) != jsonText(t, reason) {
		t.Fatalf("output refusal = %s, want %s", jsonText(t, got), jsonText(t, reason))
	}
	if launch.YieldWait(&reason) != yield || launch.YieldWait(&scheduler.Reason{Code: scheduler.ReasonNoFreeGPU}) != nil || launch.YieldWait(nil) != nil {
		t.Fatal("the yield wait is carried only with its own refusal")
	}
	// An edit preview of batch itself waits for nobody: its own instance is
	// not a holder.
	if got := launchYield(st, node, nodeInstances(t, st, node), 0, 0, yieldpolicy.Idle, req, true, "", ledgerView{excludeDeployment: batch.ID}); got != nil {
		t.Fatalf("an edit preview of the holder = %+v", got)
	}
	// An equal waits for batch to go idle.
	if reason := YieldRefusal(node, yieldpolicy.Policy{Yield: yieldpolicy.Anytime}, plan(yieldpolicy.Anytime)); jsonText(t, reason.Params["holders"]) != `[{"at_once":false,"deployment":"batch","idle_sec":30}]` {
		t.Fatalf("anytime newcomer holders = %s", jsonText(t, reason.Params["holders"]))
	}
	// A never newcomer shares with no one, and waits for nobody.
	if yield := plan(yieldpolicy.Never); yield != nil {
		t.Fatalf("never newcomer = %+v", yield)
	}
	// A never holder gives way to no one.
	if err := st.SetDeploymentYieldPolicy(batch.ID, yieldpolicy.Policy{Yield: yieldpolicy.Never}); err != nil {
		t.Fatal(err)
	}
	if yield := plan(yieldpolicy.Idle); yield != nil {
		t.Fatalf("waiting for a never holder = %+v", yield)
	}
}

func TestARefusalDoesNotExposeAnotherTenantsHolder(t *testing.T) {
	st, err := store.Open("file:planning_launch_yield_foreign_"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	node, err := st.RegisterNode("yield-foreign-node", store.HashToken("token"), "yield-foreign-node")
	if err != nil {
		t.Fatal(err)
	}
	node.GPUs = []store.GPU{{Index: 0, UUID: "foreign-gpu-0", Vendor: "nvidia", ArchID: "sm_80", ComputeCapability: "8.0", MemoryTotal: 16 << 30}}
	tenant := store.Tenant{Slug: "foreign-holder", Name: "Other tenant", Status: store.TenantStatusActive}
	if err := st.DB().Create(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	model := store.Model{TenantID: tenant.ID, Source: "local", SourceID: "other-model", Name: "other-model"}
	if err := st.DB().Create(&model).Error; err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeployment(&store.Deployment{TenantID: tenant.ID, Name: "foreign-secret-service", ModelID: model.ID, NodeID: node.ID, ServedName: "foreign-secret-service", Engine: "vllm", Sleepable: true, State: "active", YieldPolicy: yieldpolicy.Anytime})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateInstance(&store.Instance{UUID: "foreign-secret-instance", DeploymentID: dep.ID, NodeID: node.ID, State: "running", GPUIndexes: "[0]", DesiredStateJSON: sleepSpec("foreign-secret-instance", 0)}); err != nil {
		t.Fatal(err)
	}
	req := scheduler.Request{WeightBytes: 8 << 30, HeadCount: 8, GPUMemUtil: deploy.DefaultGPUMemUtil("vllm")}
	view := ledgerView{reserved: reservedAgainst(st, yieldpolicy.Idle)}
	y := launchYield(st, node, nodeInstances(t, st, node), 0, 1, yieldpolicy.Idle, req, true, "", view)
	if y == nil || len(y.Holders) != 1 {
		t.Fatalf("yield = %+v, want one redacted holder", y)
	}
	if y.Holders[0].Deployment != "another tenant workload" || y.Holders[0].Instance != "foreign-secret-instance" || y.Holders[0].DeploymentID != 0 {
		t.Fatalf("holder identity leaked: %+v", y.Holders[0])
	}
	if got := y.HolderInstances(); len(got) != 1 || got[0] != "foreign-secret-instance" {
		t.Fatalf("controller wait target = %v, want the internal holder UUID", got)
	}
	if got := y.VisibleHolderInstances(); len(got) != 0 {
		t.Fatalf("visible holder instances leaked: %v", got)
	}
	reason := YieldRefusal(node, yieldpolicy.Policy{Yield: yieldpolicy.Idle}, y)
	if strings.Contains(jsonText(t, reason.Params), "foreign-secret") {
		t.Fatalf("foreign holder leaked in refusal: %s", jsonText(t, reason.Params))
	}
}

func nodeInstances(t *testing.T, st *store.Store, node *store.Node) []store.Instance {
	t.Helper()
	insts, err := st.InstancesForNode(node.ID)
	if err != nil {
		t.Fatal(err)
	}
	return insts
}

func jsonText(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// A holder whose sleep is ordered and has not landed is counted asleep: the
// launch waits for nothing more than that sleep.
func TestALaunchWaitsForASleepAlreadyOrdered(t *testing.T) {
	st, err := store.Open("file:planning_launch_yield_ordered?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	node, err := st.RegisterNode("ordered-node", store.HashToken("token"), "ordered-node")
	if err != nil {
		t.Fatal(err)
	}
	node.GPUs = []store.GPU{{Index: 0, UUID: "gpu-0", Vendor: "nvidia", ArchID: "sm_80", ComputeCapability: "8.0", MemoryTotal: 16 << 30}}
	dep := &store.Deployment{TenantID: 1, Name: "batch", ModelID: 1, NodeID: node.ID, ServedName: "batch", Engine: "vllm", Sleepable: true, State: "active"}
	dep.TenantID = planningTestTenant(t, st)
	p, _ := yieldpolicy.Parse(yieldpolicy.Anytime, yieldpolicy.Overrides{})
	dep.SetPolicy(p)
	batch, err := st.CreateDeployment(dep)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateInstance(&store.Instance{UUID: "batch-1", DeploymentID: batch.ID, NodeID: node.ID, State: "running", GPUIndexes: "[0]", DesiredStateJSON: sleepSpec("batch-1", 0)}); err != nil {
		t.Fatal(err)
	}
	if err := st.OrderInstancesSleep(batch.ID, []string{"batch-1"}, 1, proto.SleepModeAbort); err != nil {
		t.Fatal(err)
	}
	req := scheduler.Request{WeightBytes: 8 << 30, HeadCount: 8, GPUMemUtil: deploy.DefaultGPUMemUtil("vllm")}
	view := ledgerView{reserved: reservedAgainst(st, yieldpolicy.Idle)}
	if scheduler.Schedule(req, nodeSnapshot(st, node, true, "", view)).OK {
		t.Fatal("a sleep that has not landed already freed the card")
	}
	yield := launchYield(st, node, nodeInstances(t, st, node), 0, 0, yieldpolicy.Idle, req, true, "", view)
	if yield == nil || len(yield.Holders) != 0 || yield.NodeID != node.ID || len(yield.GPUIndexes) != 1 || yield.GPUIndexes[0] != 0 {
		t.Fatalf("yield = %+v, want a wait for card 0 with no holder to put to sleep", yield)
	}
	if reason := YieldRefusal(node, yieldpolicy.Policy{Yield: yieldpolicy.Idle}, yield); reason.Code != scheduler.ReasonWaitingForYield {
		t.Fatalf("refusal = %+v", reason)
	}
}
