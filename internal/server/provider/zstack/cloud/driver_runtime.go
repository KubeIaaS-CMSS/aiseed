package cloud

import (
	"context"
	"fmt"

	"aiseed.ai/aiseed/internal/server/provider"
	"aiseed.ai/aiseed/internal/server/provider/zstack/cloud/resourceclaim"
	"aiseed.ai/aiseed/internal/server/provision"
	"aiseed.ai/aiseed/internal/server/store"
)

// NewDriver owns the assembly of Cloud's installation and resource services.
// The registry only holds a prototype; application state belongs to this copy.
func (d *Driver) NewDriver(st *store.Store, providers *provider.Service, installer provision.Installer) provider.Driver {
	return &Driver{
		store: st, installer: installer,
		resourceClaims: resourceclaim.New(st, providers),
		clientOptions:  d.clientOptions,
		diagnostics:    d.diagnostics,
	}
}

func (d *Driver) InferenceNodeLifecycleFor(nodeUUID string) (provider.InferenceNodeLifecycleHandler, error) {
	if d.resourceClaims == nil {
		return nil, fmt.Errorf("Cloud resource service is not configured")
	}
	managed, err := d.resourceClaims.IsCloudNode(nodeUUID)
	if err != nil || !managed {
		return nil, err
	}
	return d.resourceClaims, nil
}

// RecoverStartup reconciles Cloud resource mutations that were left
// unresolved by a timeout or process restart. Unresolved leases remain
// protected when the provider cannot be reached; the provider service logs the
// error and retries on a later startup.
func (d *Driver) RecoverStartup(ctx context.Context) error {
	if d.resourceClaims == nil {
		return nil
	}
	return d.resourceClaims.ReconcileCloudResourceLeases(ctx)
}

var (
	_ provider.DriverFactory                  = (*Driver)(nil)
	_ provider.InferenceNodeLifecycleProvider = (*Driver)(nil)
	_ provider.StartupRecoverer               = (*Driver)(nil)
	_ resourceclaim.HostResourceQuerier       = (*Driver)(nil)
	_ resourceclaim.ResourceMutator           = (*Driver)(nil)
	_ resourceclaim.ResourceInspector         = (*Driver)(nil)
)
