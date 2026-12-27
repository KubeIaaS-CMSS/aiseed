package deployment

import (
	"context"
	"time"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/store"
)

// testTenantIDContext gives direct deployment unit fixtures the installation
// tenant explicitly. Production callers must provide the authenticated tenant
// through Deps.TenantID; this helper is only for tests that construct a
// Service without an HTTP principal.
func testTenantIDContext(st *store.Store) func(context.Context) uint {
	var tenant store.Tenant
	if err := st.DB().Where("slug = ?", "default").First(&tenant).Error; err != nil {
		panic("load default tenant for deployment test: " + err.Error())
	}
	return func(context.Context) uint { return tenant.ID }
}

// registerNodeForTest mirrors the production onboarding boundary: a node is
// platform-owned, so deployment fixtures must explicitly grant the install
// tenant the actions their test is exercising. It keeps tests from silently
// depending on the pre-multitenant "every node is visible" behavior.
type testHelper interface{ Helper() }

func registerNodeForTest(t testHelper, st *store.Store, uuid, tokenHash, hostname string) (*store.Node, error) {
	t.Helper()
	node, err := st.RegisterNode(uuid, tokenHash, hostname)
	if err != nil {
		return nil, err
	}
	var tenant store.Tenant
	if err := st.DB().Where("slug = ?", "default").First(&tenant).Error; err != nil {
		return nil, err
	}
	_, err = st.GrantTenantResource(tenant.ID, node.ID, 1, store.ResourceTypeNode,
		[]string{store.GrantActionRead, store.GrantActionUse, store.GrantActionManage, store.GrantActionTerminal},
		time.Now().UTC(), nil)
	if err != nil {
		return nil, err
	}
	return node, nil
}

func (s *Service) applyTemplateDefaults(req *dto.DeployRequest, hardware templateHardware) (templateSelection, error) {
	return s.applyTemplateDefaultsForTenant(s.tenantID(context.Background()), req, hardware)
}
func (s *Service) selectWeightSource(spec store.InferenceSpecRow, nodeID uint, pinned []uint) (weightSource, error) {
	return s.selectWeightSourceForTenant(s.tenantID(context.Background()), spec, nodeID, pinned)
}
func (s *Service) resolveTemplateWeightModelForNode(source weightSource, original *store.InferenceModel, engine, quantization string, weightBytes int64, nodeID uint, pinned []uint, explicitProvider ...bool) (*store.Model, error) {
	return s.resolveWeightArtifactForTenant(s.tenantID(context.Background()), source, original, engine, quantization, weightBytes, nodeID, pinned, false, len(explicitProvider) > 0 && explicitProvider[0])
}

func (s *Service) resolveTemplateWeightModel(source weightSource, original *store.InferenceModel, engine, quantization string, weightBytes int64) (*store.Model, error) {
	return s.resolveTemplateWeightModelForNode(source, original, engine, quantization, weightBytes, 0, nil)
}
