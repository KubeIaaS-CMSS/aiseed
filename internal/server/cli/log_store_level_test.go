package cli

import (
	"log/slog"
	"testing"
)

func TestParseLogStoreLevel(t *testing.T) {
	cases := []struct {
		in  string
		want *slog.Level
	}{
		{"", ptrLevel(slog.LevelInfo)},
		{"info", ptrLevel(slog.LevelInfo)},
		{"INFO", ptrLevel(slog.LevelInfo)},
		{"debug", ptrLevel(slog.LevelDebug)},
		{"warn", ptrLevel(slog.LevelWarn)},
		{"error", ptrLevel(slog.LevelError)},
		{"off", nil},
	}
	for _, c := range cases {
		got, err := parseLogStoreLevel(c.in)
		if err != nil {
			t.Fatalf("parseLogStoreLevel(%q): %v", c.in, err)
		}
		if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
			t.Fatalf("parseLogStoreLevel(%q) = %v, want %v", c.in, got, c.want)
		}
	}
	for _, bad := range []string{"verbose", "trace", "on"} {
		if _, err := parseLogStoreLevel(bad); err == nil {
			t.Fatalf("parseLogStoreLevel(%q) accepted an invalid level", bad)
		}
	}
}

func ptrLevel(l slog.Level) *slog.Level { return &l }
