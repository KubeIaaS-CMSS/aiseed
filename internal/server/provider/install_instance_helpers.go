package provider

import (
	"fmt"
	"strings"

	"aiseed.ai/aiseed/internal/server/provision"
)

func stoppedInstanceError(target Instance) error {
	return fmt.Errorf("instance %q is stopped at the provider, so it has no SSH endpoint; start it there, then install again", target.ExternalID)
}

// hasInstallableSSH reports whether any listed connection supports a
// one-click install.
func hasInstallableSSH(inst Instance) bool {
	for _, connection := range inst.SSHConnections {
		if connection.InstallSupported {
			return true
		}
	}
	return false
}

func mergeInstanceDetail(listed, detailed Instance) Instance {
	if detailed.ExternalID == "" {
		detailed.ExternalID = listed.ExternalID
	}
	if detailed.Name == "" {
		detailed.Name = listed.Name
	}
	if detailed.GPUModel == "" {
		detailed.GPUModel = listed.GPUModel
	}
	if detailed.GPUCount == 0 {
		detailed.GPUCount = listed.GPUCount
	}
	if detailed.Power == "" {
		detailed.Power = listed.Power
	}
	if detailed.PricePerHr == 0 {
		detailed.PricePerHr = listed.PricePerHr
	}
	if detailed.Region == "" {
		detailed.Region = listed.Region
	}
	if detailed.Zone == "" {
		detailed.Zone = listed.Zone
	}
	if detailed.Kind == "" {
		detailed.Kind = listed.Kind
	}
	return detailed
}

func normalizeInstallConnectMode(mode string) string {
	if mode == "server_dial" {
		return "server_dial"
	}
	return "agent_dial"
}

func normalizeServerDialListen(listen string) string {
	listen = strings.TrimSpace(listen)
	if listen == "" {
		return provision.DefaultServerDialListen
	}
	return listen
}

// providerServerDialAddress is where the server dials an instance's agent:
// the address the operator gave, else the instance's public IP, with the
// listen port when the address names none (provision.ServerDialAddress).
func providerServerDialAddress(inst Instance, hostAddress, listen string) string {
	address := strings.TrimSpace(hostAddress)
	if address == "" {
		address = strings.TrimSpace(inst.PublicIP)
	}
	return provision.ServerDialAddress(address, normalizeServerDialListen(listen))
}
