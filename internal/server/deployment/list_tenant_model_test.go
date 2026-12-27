package deployment

import (
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/store"
	"testing"
)

func TestListTenantModelReferencesStayScoped(t *testing.T) {
	r := &ListRows{deploymentRows: []store.Deployment{{ID: 1, TenantID: 1, ModelID: 2}}, instanceRows: []store.Instance{{ID: 3, DeploymentID: 1}},
		models:     map[uint]*store.Model{1: {ID: 1, TenantID: 1}, 2: {ID: 2, TenantID: 2}},
		modelFiles: map[modelNodeKey]*store.ModelFile{{2, 1}: {ModelID: 2, NodeID: 1}},
		reads:      map[uint][]dto.InstanceModelFile{3: {{ModelID: 1, Path: "own"}, {ModelID: 2, Path: "foreign"}}}}
	scoped := r.ForTenant(1)
	if scoped.Model(2) != nil || scoped.ModelFile(2, 1) != nil || scoped.Model(1) == nil {
		t.Error("model or file outside projection")
	}
	if reads := scoped.ModelReads(3); len(reads) != 1 || reads[0].Path != "own" {
		t.Errorf("model reads: %+v", reads)
	}
	if r.Model(2) == nil || len(r.ModelReads(3)) != 2 || r.ForTenant(0).Model(2) != nil {
		t.Error("shared or unscoped projection")
	}
}
