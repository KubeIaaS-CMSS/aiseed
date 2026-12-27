package api

import (
	"strings"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/webterm"
)

// terminalPreflightView is the body of GET /nodes/{uuid}/terminal/settings
// and the terminal layer handed to a host-terminal capability. It is a named
// type so the capability response does not carry an opaque map.
type terminalPreflightView struct {
	Enabled             bool   `json:"enabled"`
	IdleTimeoutMin      int    `json:"idle_timeout_min"`
	MaxPerNode          int    `json:"max_per_node"`
	MaxGlobal           int    `json:"max_global"`
	ActiveTotal         int    `json:"active_total"`
	ActiveNode          int    `json:"active_node"`
	CanOpen             bool   `json:"can_open"`
	Reason              string `json:"reason"`
	ContainerSupported  bool   `json:"container_supported"`
	ContainerReason     string `json:"container_reason"`
	ContainerRuntime    string `json:"container_runtime"`
	ContainerCapability string `json:"container_capability"`
}

func (a *apiHandlers) terminalPreflight(uuid, runtimeDriver string) terminalPreflightView {
	cfg := a.d.Store.TerminalSettings()
	total, node := 0, 0
	if a.d.Terminal != nil {
		total, node = a.d.Terminal.Active(uuid)
	}

	canOpen, reason := true, ""
	switch {
	case a.d.OpenTerminal == nil || a.d.Terminal == nil:
		canOpen, reason = false, errTerminalUnavailable.Error()
	case !cfg.Enabled:
		canOpen, reason = false, webterm.ErrDisabled.Error()
	case a.d.Online != nil && !a.d.Online(uuid):
		canOpen, reason = false, errNodeOffline.Error()
	case a.d.NodeCaps != nil && !hasCap(a.d.NodeCaps(uuid), proto.CapWebterm):
		canOpen, reason = false, errAgentNoTerminal.Error()
	case total >= cfg.MaxGlobal:
		canOpen, reason = false, webterm.ErrClusterBusy.Error()
	case node >= cfg.MaxPerNode:
		canOpen, reason = false, webterm.ErrNodeBusy.Error()
	}

	// Container terminals are runtime-specific. Docker has a true exec/attach;
	// udocker advertises a controlled shell that starts a fresh proot process and
	// reconstructs the workload context from its persisted spec.
	containerSupported, containerReason, containerRuntime, containerCapability := a.containerTerminalPreflight(uuid, runtimeDriver)

	return terminalPreflightView{
		Enabled:             cfg.Enabled,
		IdleTimeoutMin:      cfg.IdleTimeoutMin,
		MaxPerNode:          cfg.MaxPerNode,
		MaxGlobal:           cfg.MaxGlobal,
		ActiveTotal:         total,
		ActiveNode:          node,
		CanOpen:             canOpen,
		Reason:              reason,
		ContainerSupported:  containerSupported,
		ContainerReason:     containerReason,
		ContainerRuntime:    containerRuntime,
		ContainerCapability: containerCapability,
	}
}

// containerTerminalPreflight is deliberately runtime-specific. A generic
// webterm.container bit is sufficient for runtimes with a true attach/exec
// primitive (for example Docker). udocker uses its own bit because the shell is
// simulated through a fresh proot invocation with explicit workload context;
// the UI can explain that relationship without pretending it is an attach.
func (a *apiHandlers) containerTerminalPreflight(uuid, runtimeDriver string) (supported bool, reason, runtimeName, capability string) {
	runtimeName = strings.ToLower(strings.TrimSpace(runtimeDriver))
	if runtimeName == "" {
		runtimeName = "unknown"
	}
	if isUdockerRuntime(runtimeName) {
		capability = proto.CapWebtermContainerUdocker
		if a.d.NodeCaps == nil || !hasCap(a.d.NodeCaps(uuid), proto.CapWebtermContainerUdocker) {
			return false, errUdockerCapability.Error(), runtimeName, capability
		}
		return true, "", runtimeName, capability
	}
	capability = proto.CapWebtermContainer
	if a.d.NodeCaps == nil || !hasCap(a.d.NodeCaps(uuid), proto.CapWebtermContainer) {
		return false, errAgentNoContainerTerm.Error(), runtimeName, capability
	}
	return true, "", runtimeName, capability
}
