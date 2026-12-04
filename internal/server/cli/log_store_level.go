package cli

import (
	"log/slog"
	"strings"

	"aiseed.ai/aiseed/internal/server/serverconfig"
)

// parseLogLevel resolves the log level for the rotated file and stderr.
func parseLogLevel(level string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// parseLogStoreLevel resolves the server-log-to-store floor. nil means "off":
// no collector is installed and RunSelfLogs is a no-op.
func parseLogStoreLevel(level string) (*slog.Level, error) {
	if err := serverconfig.ValidateLogStoreLevel(level); err != nil {
		return nil, err
	}
	var l slog.Level
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		l = slog.LevelDebug
	case "warn":
		l = slog.LevelWarn
	case "error":
		l = slog.LevelError
	case "", "info":
		l = slog.LevelInfo
	default: // "off"
		return nil, nil
	}
	return &l, nil
}
