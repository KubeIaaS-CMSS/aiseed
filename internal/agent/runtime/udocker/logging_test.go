package udocker

import "testing"

// cliArgsMutate gates the udocker CLI audit trail: every invocation that
// changes containers, images or the installation itself logs at INFO, pure
// reads stay at Debug. The subcommand is the first non-flag argument because
// udo callers pass flags such as --execmode=P1 or --name= before positionals.
func TestCliArgsMutate(t *testing.T) {
	mutating := [][]string{
		{"create", "--name=aiseed-1", "img"},
		{"setup", "--execmode=P1", "aiseed-1"},
		{"setup", "--nvidia", "aiseed-1"},
		{"rm", "aiseed-1"},
		{"run", "aiseed-1", "curl", "-s", "localhost"},
		{"install"},
		{"pull", "img"},
		{"load", "-i=/tmp/a.tar", "repo"},
		{"rmi", "repo"},
		{"tag", "src", "dst"},
	}
	for _, args := range mutating {
		if !cliArgsMutate(args) {
			t.Errorf("cliArgsMutate(%q) = false, want true", args)
		}
	}
	reads := [][]string{
		{"inspect", "aiseed-1"},
		{"--version"},
		{"images"},
		{"images", "--list", "img"},
		{},
	}
	for _, args := range reads {
		if cliArgsMutate(args) {
			t.Errorf("cliArgsMutate(%q) = true, want false", args)
		}
	}
}
