package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/provision"
	"aiseed.ai/aiseed/internal/server/store"
)

type nodeDeleteResponse struct {
	Status           string `json:"status"`
	AgentUninstalled bool   `json:"agent_uninstalled"`
}

func (a *apiHandlers) deleteNode(w http.ResponseWriter, r *http.Request) {
	ids, parseErr := relatedDeletionIDs(r)
	if parseErr != nil {
		writeRelatedDeletionInputError(w)
		return
	}
	tenantID := requestTenantID(r.Context())
	if len(ids) > 0 {
		principal, ok := requestPrincipal(r)
		if !ok || tenantID == 0 {
			writeProductError(w, http.StatusConflict, ErrorTenantContextRequired, "select a tenant before deleting deployments", nil)
			return
		}
		if !auth.TenantRoleAllows(principal.TenantRole, auth.TenantRoleOperator) {
			writeProductError(w, http.StatusForbidden, ErrorTenantRoleRequired, "tenant role does not permit deployment deletion", map[string]any{"required_role": auth.TenantRoleOperator})
			return
		}
	}
	force := false
	if values, present := r.URL.Query()["force"]; present {
		var err error
		if len(values) != 1 {
			writeProductError(w, http.StatusBadRequest, ErrorNodeDeleteForceInvalid, "force must be a single boolean", nil)
			return
		}
		force, err = strconv.ParseBool(values[0])
		if err != nil {
			writeProductError(w, http.StatusBadRequest, ErrorNodeDeleteForceInvalid, "force must be a single boolean", nil)
			return
		}
	}
	uuid := chi.URLParam(r, "uuid")
	node, err := a.d.Store.NodeByUUID(uuid)
	if err != nil {
		a.writeNodeDeleteError(w, err)
		return
	}
	instances, err := a.d.Store.InstancesForNode(node.ID)
	if err != nil {
		a.writeNodeDeleteError(w, err)
		return
	}
	// A row only waiting to be removed (a replica moved away while the node
	// was offline) does not keep the node: it goes with it.
	running := 0
	for _, inst := range instances {
		if inst.State != proto.InstRemoving && inst.State != proto.InstPendingRemoval {
			running++
		}
	}
	if running != 0 {
		writeProductError(w, http.StatusConflict, ErrorNodeDeleteHasInstances, "stop deployments before deleting the node", nil)
		return
	}
	if len(ids) > 0 {
		if err := a.d.Store.CheckNodeRelatedDeletionForTenant(uuid, ids, tenantID); err != nil {
			if errors.Is(err, store.ErrStateChanged) {
				writeRelatedDeletionChanged(w)
			} else {
				a.writeNodeDeleteError(w, err)
			}
			return
		}
	}
	// Keep the agent available to finish an unresolved deletion. Hold the
	// reservation across SSH uninstall so no new eviction or launch can start
	// after the preflight check but before the node record is removed.
	release, reserved := a.d.Store.TryEvictNodeCache(node.ID)
	if !reserved {
		writeProductError(w, http.StatusConflict, ErrorNodeDeleteCacheBusy, "node cache is busy; retry node deletion later", nil)
		return
	}
	defer release()
	files, err := a.d.Store.ModelFilesForNode(node.ID)
	if err != nil {
		a.writeNodeDeleteError(w, err)
		return
	}
	for _, file := range files {
		if file.State == proto.MFDeleting {
			a.writeNodeDeleteError(w, store.ErrCacheDeletionPending)
			return
		}
	}
	// A Kubernetes node's agent belongs to its cluster's DaemonSet, and a Slurm
	// node's to the cluster's health check; nothing here can uninstall either.
	// The node comes back while the DaemonSet still selects it or the health
	// check still runs (the cluster is where it is removed).
	if !force && node.KubeClusterID == 0 && node.SlurmClusterID == 0 {
		if !node.HasSSHCredential {
			writeProductError(w, http.StatusConflict, ErrorNodeDeleteSSHRequired,
				"normal deletion requires saved SSH credentials to uninstall the agent; node retained. Configure SSH and retry, or uninstall the agent manually and use force=true to remove only its management record", nil)
			return
		}
		if err := a.uninstallNode(r.Context(), node); err != nil {
			writeProductError(w, http.StatusConflict, ErrorNodeUninstallUnconfirmed,
				"agent uninstall over SSH was not confirmed; node and SSH credentials retained. Fix SSH and retry, or uninstall the agent manually and use force=true to remove only its management record: "+err.Error(), map[string]any{"detail": err.Error()})
			return
		}
	}
	var deleteErr error
	if len(ids) == 0 {
		deleteErr = a.d.Store.DeleteNode(uuid)
	} else {
		deleteErr = a.d.Store.DeleteNodeWithStoppedDeploymentsForTenant(uuid, ids, tenantID)
	}
	if err := deleteErr; err != nil {
		if errors.Is(err, store.ErrStateChanged) {
			writeRelatedDeletionChanged(w)
			return
		}
		if !force {
			err = wrapProductError(ErrorNodeDeleteCleanupFailed,
				"agent uninstalled, but node record cleanup failed: "+err.Error(), map[string]any{"detail": err.Error()}, err)
		}
		a.writeNodeDeleteError(w, err)
		return
	}
	if a.d.CardHealth != nil {
		a.d.CardHealth.ForgetNode(uuid, node.ID)
	}
	// Deleting a Slurm node takes it off its entry's list too (the node may
	// have left the cluster with no agent left to say so); the next report
	// stores the list whole again, even when it is the one remembered, so a
	// node still in the cluster comes back on it.
	if node.SlurmClusterID != 0 {
		a.slurm.ListChanged(node.SlurmClusterID)
	}
	if a.d.KickNode != nil {
		a.d.KickNode(uuid)
	}
	writeJSON(w, http.StatusOK, nodeDeleteResponse{Status: "deleted", AgentUninstalled: !force})
}

func (a *apiHandlers) uninstallNode(ctx context.Context, node *store.Node) error {
	uninstaller, ok := a.d.NodeInstaller.(interface {
		UninstallAgent(context.Context, provision.SSHProbeRequest) error
	})
	if !ok {
		return fmt.Errorf("SSH agent uninstaller is not configured")
	}
	credential, secrets, err := a.d.Store.GetNodeSSHCredential(node.UUID)
	if err != nil {
		return fmt.Errorf("read node SSH credentials: %w", err)
	}
	return uninstaller.UninstallAgent(ctx, provision.SSHProbeRequest{
		Host: credential.Host, Port: credential.Port, User: credential.User,
		// The token picks this node's agent on a host that runs several.
		ServerURL: node.ServerURL, Token: node.Token,
		SSHAuth: provision.SSHAuth{
			Password: secrets.Password, PrivateKeyPEM: secrets.PrivateKeyPEM, PlatformKey: a.platformKey(),
		},
	})
}

func (a *apiHandlers) writeNodeDeleteError(w http.ResponseWriter, err error) {
	status := http.StatusConflict
	if errors.Is(err, store.ErrNotFound) {
		status = http.StatusNotFound
	}
	writeErr(w, status, err)
}

func (a *apiHandlers) nodeDeletionPreview(w http.ResponseWriter, r *http.Request) {
	uuid := chi.URLParam(r, "uuid")
	rows, err := a.d.Store.NodeDeletionPlanForTenant(uuid, requestTenantID(r.Context()))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	node, err := a.d.Store.NodeByUUID(uuid)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	instances, err := a.d.Store.InstancesForNode(node.ID)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	idle := true
	for _, inst := range instances {
		if inst.State != proto.InstRemoving && inst.State != proto.InstPendingRemoval {
			idle = false
			break
		}
	}
	out := relatedDeletionDTO(rows, idle, false)
	if principal, ok := requestPrincipal(r); !ok || !auth.TenantRoleAllows(principal.TenantRole, auth.TenantRoleOperator) {
		out.CanDeleteWithRelated = false
		out.EligibleIDs = []uint{}
		for i := range out.RelatedDeployments {
			if out.RelatedDeployments[i].CanDelete {
				out.RelatedDeployments[i].CanDelete = false
				out.RelatedDeployments[i].ReasonCode = ErrorTenantRoleRequired
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}
