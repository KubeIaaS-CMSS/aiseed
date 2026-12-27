package controller

import (
	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/store"
)

// modelForDeployment keeps controller-side model reads behind the same tenant
// boundary as the API. A deployment is the durable owner of the model
// reference, so workers must never resolve that foreign key globally when the
// deployment already carries a tenant.
func (c *Controller) modelForDeployment(dep *store.Deployment, modelID uint) (*store.Model, error) {
	if dep == nil {
		return nil, store.ErrTenantContextRequired
	}
	return c.store.GetModelForTenant(modelID, dep.TenantID)
}

func (c *Controller) modelFilesForModel(modelID, tenantID uint) ([]store.ModelFile, error) {
	if tenantID == 0 {
		return nil, store.ErrTenantContextRequired
	}
	if _, err := c.store.GetModelForTenant(modelID, tenantID); err != nil {
		return nil, err
	}
	return c.store.ModelFilesForModelForTenant(modelID, tenantID)
}

func (c *Controller) modelForCopy(modelID, tenantID uint) (*store.Model, error) {
	return c.store.GetModelForTenant(modelID, tenantID)
}

func (c *Controller) storageForCopy(storageID, tenantID uint) (*store.Storage, error) {
	if tenantID == 0 {
		return nil, store.ErrTenantContextRequired
	}
	ok, err := c.store.TenantHasResourceAction(tenantID, store.ResourceTypeStorage, storageID, store.GrantActionUse, c.now().UTC())
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, store.ErrNotFound
	}
	return c.store.StorageByIDForTenant(storageID, tenantID)
}

func (c *Controller) modelFileAtForCopy(ref store.FileRef, tenantID uint) (*store.ModelFile, error) {
	return c.store.ModelFileAtForTenant(ref, tenantID)
}

func (c *Controller) modelFileByIDForCopy(id, tenantID uint) (*store.ModelFile, error) {
	return c.store.ModelFileByIDForTenant(id, tenantID)
}

func (c *Controller) nodeForTransfer(uuid string, tenantID uint) (*store.Node, error) {
	return c.store.NodeWithGPUsForTenant(uuid, tenantID, store.GrantActionUse)
}

func (c *Controller) nodeByIDForTransfer(id, tenantID uint) (*store.Node, error) {
	if tenantID == 0 {
		return nil, store.ErrTenantContextRequired
	}
	ok, err := c.store.TenantHasResourceAction(tenantID, store.ResourceTypeNode, id, store.GrantActionUse, c.now().UTC())
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, store.ErrNotFound
	}
	return c.store.NodeByID(id)
}

func (c *Controller) syncingModelFileForTenant(modelID, nodeID, tenantID uint) (*store.ModelFile, error) {

	mf, err := c.store.ModelFileAtForTenant(store.FileRef{ModelID: modelID, NodeID: nodeID}, tenantID)
	if err != nil {
		return nil, err
	}
	if mf.State != proto.MFSyncing {
		return nil, store.ErrNotFound
	}
	return mf, nil
}
