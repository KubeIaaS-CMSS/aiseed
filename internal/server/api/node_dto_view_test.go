package api

import (
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/store"
)

// toNodeDTO is n's API view with no scheduling holder registered, as the
// wire tests that predate holders build it.
func toNodeDTO(n *store.Node) dto.Node { return nodeDTO(n, false, store.NodeHold{}) }
