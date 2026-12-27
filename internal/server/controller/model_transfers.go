package controller

import (
	"context"

	"aiseed.ai/aiseed/internal/server/store"
)

// ModelTransfers are the model file transfers an operator asks for: a peer
// sync to a node, its probe and its cancel, and a copy between storages. They
// run on the controller's transfer machinery, the one the controller's own
// peer syncs use, so an operator's transfer and an automatic one share the
// run table and cannot both own a model file.
type ModelTransfers struct{ c *Controller }

// Transfers is the operator's view of the controller's model transfers.
func (c *Controller) Transfers() ModelTransfers { return ModelTransfers{c: c} }

// SyncForTenant starts or retries a peer transfer of the model to the node. An empty
// sourceUUID lets the controller choose the source; rateLimitKiB is per
// target transfer, and -1 keeps the rate the row last recorded.
func (t ModelTransfers) SyncForTenant(ctx context.Context, tenantID, modelID uint, nodeUUID, sourceUUID string, rateLimitKiB int) (*store.ModelFile, error) {
	return t.c.syncModelToNode(ctx, tenantID, modelID, nodeUUID, sourceUUID, rateLimitKiB)
}

// ProbeForTenant asks the target node to accept the transfer a peer sync of the model
// from the source would start (same paths and addresses) without copying:
// the source must still hold the whole model.
func (t ModelTransfers) ProbeForTenant(ctx context.Context, tenantID, modelID uint, targetUUID, sourceUUID string) error {
	return t.c.probeModelSync(ctx, tenantID, modelID, targetUUID, sourceUUID)
}

// CancelForTenant stops the model's peer transfer to the node: the coordinator here
// and the listener on the target.
func (t ModelTransfers) CancelForTenant(ctx context.Context, tenantID, modelID uint, nodeUUID string) (*store.ModelFile, error) {
	return t.c.cancelModelSync(ctx, tenantID, modelID, nodeUUID)
}

// CopyForTenant copies model files within the authenticated tenant.
func (t ModelTransfers) CopyForTenant(ctx context.Context, tenantID, modelID uint, src, dst store.FileRef, rateLimitKiB int) (*store.ModelFile, error) {
	return t.c.copyModelFileForTenant(ctx, tenantID, modelID, src, dst, rateLimitKiB)
}
