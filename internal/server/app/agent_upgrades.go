package app

import (
	"log/slog"
	"path/filepath"

	"aiseed.ai/aiseed/internal/server/agentbin"
	"aiseed.ai/aiseed/internal/server/agentupgrade"
	"aiseed.ai/aiseed/internal/server/hub"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/version"
)

func newAgentUpgrades(st *store.Store, h *hub.Hub, gw agentupgrade.Gateway, dataDir string, agents agentbin.Files, log *slog.Logger) (*agentupgrade.Service, error) {
	dir := filepath.Join(dataDir, "dl")
	svc, err := agentupgrade.New(st, agentupgrade.Config{
		TargetVersion:   version.Version,
		ArtifactDir:     filepath.Join(dataDir, "agent-upgrades", "artifacts"),
		BinaryAvailable: func(name string) bool { return agents.Available(dir, name, version.Version) },
		ReadBinary:      func(name string) ([]byte, error) { return agents.ReadVerified(dir, name, version.Version) },
		Transport:       h, Gateway: gw, Logger: log,
	})
	if err != nil {
		return nil, err
	}
	h.SetAgentUpgradeObserver(svc.Observe)
	return svc, nil
}
