package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"aiseed.ai/aiseed/internal/accelerator"
	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/partitioncap"
	"aiseed.ai/aiseed/internal/server/store"
)

const bytesPerGiB = 1024 * 1024 * 1024

// nodeDuplicateIdentityTTL is how long a recorded identity conflict is shown.
// The hub refreshes it while two agents keep trading the node's session, so a
// record that stops being refreshed falls out of the view by itself: no second
// write has to clear it.
const nodeDuplicateIdentityTTL = 15 * time.Minute

// nodeDuplicateSeenAt is when another host last took this node's session from
// the agent holding it, if that was recent enough to still explain the node
// answering to a name it keeps changing.
func nodeDuplicateSeenAt(n *store.Node) *time.Time {
	if n.DuplicateSeenAt == nil || time.Since(*n.DuplicateSeenAt) > nodeDuplicateIdentityTTL {
		return nil
	}
	return n.DuplicateSeenAt
}

// nodeView is n as the API shows it, with the registered scheduling
// holders' answer for it.
func (a *apiHandlers) nodeView(n *store.Node, r *http.Request) dto.Node {
	view := a.nodeConnectionView(*n)
	out := nodeDTO(&view, false, a.nodeHold(n))
	a.limitNodeAddressActions(r, &out)
	return out
}

func (a *apiHandlers) nodeViewWithToken(n *store.Node) dto.Node {
	view := a.nodeConnectionView(*n)
	return nodeDTO(&view, true, a.nodeHold(n))
}

func (a *apiHandlers) nodeHold(n *store.Node) store.NodeHold {
	if a.d.Store == nil {
		return store.NodeHold{}
	}
	return a.d.Store.HoldOf(n)
}

func nodeDTO(n *store.Node, includeToken bool, hold store.NodeHold) dto.Node {
	d := dto.Node{
		UUID:                      n.UUID,
		Scheduling:                nodeSchedulingName(n.Scheduling),
		SchedulingBy:              string(n.SchedulingBy),
		CordonReason:              n.CordonReason(),
		Uncordon:                  nodeUncordon(n, hold),
		Name:                      n.Name,
		State:                     n.ConnectionState(),
		Hostname:                  n.Hostname,
		OS:                        n.OS,
		Kernel:                    n.Kernel,
		Arch:                      n.Arch,
		CPUModel:                  n.CPUModel,
		CPUCores:                  n.CPUCores,
		MemTotalGiB:               float64(n.MemTotalKB) * 1024 / bytesPerGiB,
		DiskTotalGiB:              float64(n.DiskTotalKB) * 1024 / bytesPerGiB,
		GPUCount:                  n.GPUCount,
		GPUVendor:                 nodeDTOGPUVendor(n),
		GPUDriver:                 nodeDTOGPUDriver(n),
		NvidiaDriver:              n.NvidiaDriver,
		Framework:                 n.Framework,
		FrameworkVersion:          n.FrameworkVersion,
		RuntimeDriver:             n.RuntimeDriver,
		RuntimePreference:         n.RuntimePreference,
		RuntimeChoices:            nodeDTORuntimeChoices(n),
		RuntimePlugin:             n.RuntimePlugin,
		Runtimes:                  nodeDTORuntimes(n),
		PartitionCapabilities:     partitioncap.ForNode(n),
		ManagementAddress:         managementIP(*n),
		ServerURL:                 n.ServerURL,
		ServerURLEditable:         nodeServerURLEditable(n),
		ServerDialAddressEditable: nodeServerDialAddressEditable(n),
		ConnectMode:               n.ConnectMode,
		ServerDialAddress:         n.ServerDialAddress,
		ServerDialListen:          n.ServerDialListen,
		AgentVersion:              n.AgentVersion,
		LastRemoteAddr:            n.LastRemoteAddr,
		LastRejectReason:          n.LastRejectReason,
		LastRejectAt:              utcTimePtr(n.LastRejectAt),
		LastSeenAt:                utcTimePtr(n.LastSeenAt),
		RecoveryPhase:             n.RecoveryPhase,
		RecoveryAttempts:          n.RecoveryAttempts,
		LastProbeAt:               utcTimePtr(n.LastProbeAt),
		LastRecoveryError:         n.LastRecoveryError,
		LastRecoveryCode:          n.LastRecoveryCode,
		HasSSHCredential:          n.HasSSHCredential,
		CreatedAt:                 utcTime(n.CreatedAt),
		GPUs:                      make([]dto.GPU, 0, len(n.GPUs)),
	}
	if hold.Held() {
		pe := hold.ProductError()
		d.CordonMessage = &dto.ProductMessage{Code: pe.Code(), Params: pe.Params(), Message: pe.Error()}
	}
	if at := nodeDuplicateSeenAt(n); at != nil {
		d.DuplicateHost, d.DuplicateSeenAt = n.DuplicateHost, at
	}
	d.Labels, _ = store.NodeLabels(n.Labels)
	if d.Labels == nil {
		d.Labels = map[string]string{}
	}
	if includeToken {
		// The command carries the token, so it goes out only where the
		// token itself does.
		d.Token = n.Token
		d.InstallCommand = nodeInstallCommandFor(n)
	}
	if n.PathUsage != "" {
		var usage any
		if json.Unmarshal([]byte(n.PathUsage), &usage) == nil {
			d.PathUsage = usage
		}
	}
	d.RuntimeGPUBlocked = n.RuntimeGPUBlocked
	d.RuntimeGPUPlugin = accelerator.RuntimeGPUPlugin(n.GPUVendor, n.RuntimeDriver)
	if n.RuntimeFallbackFrom != "" {
		d.RuntimeFallbackFrom = n.RuntimeFallbackFrom
		d.RuntimeFallbackReason = n.RuntimeFallbackReason
		d.RuntimeFallbackPlugin = accelerator.RuntimeGPUPlugin(n.GPUVendor, n.RuntimeFallbackFrom)
		d.RuntimeFallbackSocket = runtimeSocketDenialDTO(n.RuntimeSocketDenial())
	}
	d.SlurmNode, d.SlurmUnavailable, d.SlurmReason = n.SlurmNode, n.SlurmUnavailable, n.SlurmReason
	d.SlurmFixes = slurmFixes(n)
	d.AcceleratorPreference = n.AcceleratorPreference
	d.AcceleratorVendors = acceleratorChoices(n)
	d.GPUProbeError = n.GPUProbeError
	d.GPUProbeFailedAt = utcTimePtr(n.GPUProbeFailedAt)
	if n.TopoJSON != "" {
		d.Topology = dto.ParseNodeTopology(n.TopoJSON)
	}
	partitionReports := partitioncap.Decode(n)
	for i := range n.GPUs {
		g := &n.GPUs[i]
		arch := n.ArchOf(*g)
		evidence, guide := gpuHealthDetail(g)
		d.GPUs = append(d.GPUs, dto.GPU{
			Index:                 g.Index,
			UUID:                  g.UUID,
			Name:                  g.Name,
			ComputeCapability:     g.ComputeCapability,
			ArchFamily:            arch.Family,
			Vendor:                g.Vendor,
			ArchID:                arch.ID,
			MemoryTotalBytes:      g.MemoryTotal,
			MemoryCapacityKnown:   gpuMemoryCapacityKnown(g.MemoryTotal),
			PowerLimitWatts:       g.PowerLimitWatts,
			PCIeBDF:               g.PCIeBDF,
			NUMANode:              g.NUMANode,
			PartitionCapabilities: partitionReports.ForGPU(g),
			MIGEnabled:            g.MIGEnabled,
			Ownership:             g.Ownership,
			ForeignProcesses:      g.ForeignUse(),
			SchedulingStopped:     g.SchedulingStopped,
			SchedulingAllowed:     g.SchedulingAllowedAt != nil,
			SchedulingActions:     g.SchedulingActions(),
			Schedulable:           g.CanTakeWork(),
			HealthStatus:          g.HealthStatus,
			HealthCode:            g.HealthCode,
			HealthMessage:         g.HealthMessage,
			HealthEvidence:        evidence,
			HealthGuide:           guide,
		})
	}
	return d
}

func nodeDTOGPUVendor(n *store.Node) string {
	if n.GPUVendor != "" {
		return n.GPUVendor
	}
	if n.NvidiaDriver != "" {
		return "nvidia"
	}
	for _, gpu := range append(n.OwnedGPUs(), n.GPUs...) {
		if gpu.Vendor != "" {
			return gpu.Vendor
		}
	}
	return ""
}

func nodeDTOGPUDriver(n *store.Node) string {
	vendor := nodeDTOGPUVendor(n)
	if n.GPUDriver != "" {
		return accelerator.NormalizeDriverVersion(vendor, n.GPUDriver)
	}
	return accelerator.NormalizeDriverVersion(vendor, n.NvidiaDriver)
}

// nodeDTORuntimeChoices is what the runtime selector offers: nothing for a
// Kubernetes node, whose instances are pods; only automatic on a Mac, where
// a container runtime would run in a VM without the Metal GPU and the host
// driver is the way; every driver otherwise.
func nodeDTORuntimeChoices(n *store.Node) []string {
	switch {
	case n.KubeClusterID != 0:
		return nil
	case n.OS == "darwin":
		return []string{proto.RuntimePreferenceAuto}
	}
	return []string{proto.RuntimePreferenceAuto, proto.RuntimePreferenceDocker, proto.RuntimePreferenceNerdctl, proto.RuntimePreferenceUdocker}
}

func nodeDTORuntimes(n *store.Node) []string {
	if n.Runtimes != "" {
		var out []string
		if json.Unmarshal([]byte(n.Runtimes), &out) == nil && len(out) > 0 {
			return out
		}
	}
	if n.RuntimeDriver != "" {
		return []string{n.RuntimeDriver}
	}
	return nil
}

// Uncordon values (dto.Node.Uncordon).
const (
	nodeUncordonAllowed = "allowed"
	nodeUncordonConfirm = "confirm"
	nodeUncordonRefused = "refused"
)

// nodeUncordon is what turning n's scheduling back on does: refused while
// held (store.SetNodeScheduling answers ErrNodeHeld); confirm while the
// platform has a reason to cordon it, which it does again on the next
// report; otherwise allowed.
func nodeUncordon(n *store.Node, hold store.NodeHold) string {
	if hold.Held() {
		return nodeUncordonRefused
	}
	cards := make([]proto.GPUInfo, 0, len(n.GPUs))
	for _, g := range n.GPUs {
		cards = append(cards, proto.GPUInfo{Ownership: g.Ownership, HealthCode: g.HealthCode})
	}
	if store.PlatformCordonReason(n.RuntimeGPUBlocked, n.KubeUnschedulable, n.SlurmUnavailable, cards) != "" {
		return nodeUncordonConfirm
	}
	return nodeUncordonAllowed
}

// nodeServerURLEditable says the node keeps a server address an
// administrator may change: one given at enrollment for an agent that dials
// the server. A node the server dials keeps none (ADR 0098), and a
// Kubernetes or Slurm node enrolls itself without one: it is never
// reinstalled on its host, so no host install command may appear for it.
func nodeServerURLEditable(n *store.Node) bool {
	return n.ConnectMode != "server_dial" && n.KubeClusterID == 0 && n.SlurmClusterID == 0 && n.SlurmNode == "" && strings.TrimSpace(n.ServerURL) != ""
}

// fillNodeAgentServerURL sets, on each node whose server address can change,
// the address its agent reports dialing right now when that differs from the
// recorded one, for an administrator to adopt. The server never adopts it on
// its own: anyone holding the node's token could report any address, and the
// recorded one drives SSH recovery and the reinstall command.
func (a *apiHandlers) fillNodeAgentServerURL(out []dto.Node) {
	if a.d.NodeRuntime == nil {
		return
	}
	for i := range out {
		if !out[i].ServerURLEditable {
			continue
		}
		dialed := a.d.NodeRuntime.DialedServerURL(out[i].UUID)
		if dialed != "" && dialed != strings.TrimRight(out[i].ServerURL, "/") {
			out[i].AgentServerURL = dialed
		}
	}
}

func nodeServerDialAddressEditable(n *store.Node) bool {
	return n.ConnectMode == "server_dial" && n.KubeClusterID == 0 && n.SlurmClusterID == 0 && n.SlurmNode == ""
}

// limitNodeAddressActions applies the caller's authorization to resource
// eligibility before any list, detail or mutation response reaches the UI.
func (a *apiHandlers) limitNodeAddressActions(r *http.Request, view *dto.Node) {
	if claims, ok := a.claimsFromRequest(r); !ok || claims.Role != "admin" {
		view.ServerURLEditable = false
		view.ServerDialAddressEditable = false
	}
}
