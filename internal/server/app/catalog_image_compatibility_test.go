package app

import (
	"encoding/json"
	"slices"
	"testing"

	"aiseed.ai/aiseed/internal/server/parallelism"
	"aiseed.ai/aiseed/internal/server/planning"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestTemplateExportPreservesCapturedImageCompatibility(t *testing.T) {
	f := newTemplateFixture(t)
	mustCreateRow(t, f.st.DB().Model(&store.Deployment{TenantID: 1}).Where("id = ?", f.deployment.ID).Update("quick_params", `{"max_model_len":4096,"gpu_memory_utilization":0.9,"kv_offloading_size":2}`).Error)
	image := &store.Image{ImageRef: f.instance.Image, Source: "official", Engine: "vllm", Enabled: true, KVNeedsHMAOff: true}
	if _, err := f.st.UpsertImage(image); err != nil {
		t.Fatal(err)
	}
	f.persistRuntimeLaunch(t)
	dep, _ := f.st.GetDeployment(f.deployment.ID)
	node, _ := f.st.NodeByID(f.instance.NodeID)
	model, _ := f.st.GetModel(f.model.ID)
	req, _, _, err := planning.DeploymentLaunch(dep, nil, node, model, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Source.Image = f.instance.Image
	req.ImageKV, err = planning.ImageKVOffloadOf(f.st, req.Source.Image)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := planning.ResolveAllocatedLaunch(req, []int{0}, 1, parallelism.Spec{TP: 1, PP: 1, NNodes: 1}, 30000, nil, model.WeightBytes, false)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(plan.Resolved.Argv, "--disable-hybrid-kv-cache-manager") {
		t.Fatal("fixture must capture the image-injected flag")
	}
	desired, err := f.instance.DesiredState()
	if err != nil {
		t.Fatal(err)
	}
	desired.ResolvedLaunch = plan.Resolved
	raw, err := json.Marshal(desired)
	if err != nil {
		t.Fatal(err)
	}
	mustCreateRow(t, f.st.DB().Model(&store.Instance{}).Where("id = ?", f.instance.ID).Update("spec", string(raw)).Error)
	if _, err := loadTemplateSource(f.st, f.deployment.TenantID, dep.ID, nil); err != nil {
		t.Fatalf("unchanged captured launch cannot export: %v", err)
	}
	image.KVNeedsHMAOff = false
	image.KVMemoryTier = "unsupported"
	if _, err := f.st.UpsertImage(image); err != nil {
		t.Fatal(err)
	}
	if _, err := loadTemplateSource(f.st, f.deployment.TenantID, dep.ID, nil); err != nil {
		t.Fatalf("new catalog facts changed an existing launch export: %v", err)
	}
}
