package proxy

import (
	"aiseed.ai/aiseed/internal/server/proxy/plane"
	"aiseed.ai/aiseed/internal/server/proxy/storeplane"
	"aiseed.ai/aiseed/internal/server/store"
)

// storeOf returns the store behind a gateway's source, for the tests that
// seed and inspect rows directly. Production code has no such way back: the
// architecture check keeps the adapter package out of the gateway.
func storeOf(src plane.Source) *store.Store {
	if s, ok := src.(*storeplane.Source); ok && s != nil {
		return s.Store
	}
	return nil
}
