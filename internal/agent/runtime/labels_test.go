package runtime

import (
	"slices"
	"testing"
)

func TestLabelArgsAreSortedAndSkipEmpty(t *testing.T) {
	got := LabelArgs(map[string]string{
		"aiseed.server": "https://gw.example:8800",
		"aiseed.node":   "node-a",
		"aiseed.empty":  "",
		"":                "no-key",
	})
	want := []string{"--label", "aiseed.node=node-a", "--label", "aiseed.server=https://gw.example:8800"}
	if !slices.Equal(got, want) {
		t.Fatalf("LabelArgs = %q, want %q", got, want)
	}
	if got := LabelArgs(nil); len(got) != 0 {
		t.Fatalf("LabelArgs(nil) = %q, want none", got)
	}
}
