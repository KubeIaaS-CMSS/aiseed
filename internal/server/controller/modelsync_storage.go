package controller

import (
	"errors"

	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/internal/server/netplan"
	"aiseed.ai/aiseed/internal/server/store"
)

// storagePath is the network a copy between two nodes uses; see
// network.Service.StoragePath.
func (c *Controller) storagePath(source, target *store.Node) (netplan.StoragePath, error) {
	path, err := c.networks.StoragePath(source.ID, target.ID)
	if errors.Is(err, netplan.ErrNoStoragePath) {
		return path, messages.NoStoragePath(source.DisplayName(), target.DisplayName())
	}
	return path, err
}
