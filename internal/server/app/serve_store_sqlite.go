package app

import (
	"log/slog"

	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/store"
)

// openServeStore opens the single-node SQLite store.
func openServeStore(cfg Config, events *bus.Bus, log *slog.Logger) (*store.Store, string, error) {
	st, master, err := openCredentialStore(cfg, events, log)
	return st, master, err
}
