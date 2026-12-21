package gpu

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func TestIluvatarAndMooreThreadsDiscardPartialInventoryOnCommandFailure(t *testing.T) {
	shortVendorCLITimeouts(t, time.Second, time.Second)
	// Caller cancellation leaves read-only queries running. Drain them before
	// restoring the shared clocks or letting later tests change those clocks.
	t.Cleanup(func() { waitIdle(t, "") })
	for _, tc := range []struct {
		name, tool, fixture string
		inventory           func(context.Context) error
	}{
		{"Iluvatar", "ixsmi", "iluvatar-query-gpu-info.csv", func(ctx context.Context) error {
			cards, err := (&IluvatarProber{}).list(ctx)
			if len(cards) != 0 {
				t.Fatalf("failed command published %d cards", len(cards))
			}
			return err
		}},
		{"MooreThreads", "mthreads-gmi", "mthreads-s4000-8cards.json", func(ctx context.Context) error {
			inv, err := (&MooreThreadsProber{}).inventory(ctx)
			if len(inv.Cards) != 0 {
				t.Fatalf("failed command published %d cards", len(inv.Cards))
			}
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture, err := filepath.Abs(filepath.Join("testdata", tc.fixture))
			if err != nil {
				t.Fatal(err)
			}
			for _, failure := range []struct{ name, tail string }{
				{"permission", "echo 'permission denied' >&2\nexit 126\n"},
				{"timeout", "exec /bin/sleep 5\n"},
			} {
				t.Run(failure.name, func(t *testing.T) {
					dir := fakeCLI(t, tc.tool, fmt.Sprintf("/bin/cat '%s'\n%s", fixture, failure.tail))
					t.Setenv("PATH", dir)
					if err := tc.inventory(t.Context()); err == nil {
						t.Fatal("failed command's complete-looking partial output was accepted")
					}
				})
			}
			t.Run("cancelled", func(t *testing.T) {
				dir := fakeCLI(t, tc.tool, fmt.Sprintf("/bin/cat '%s'\n", fixture))
				t.Setenv("PATH", dir)
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				if err := tc.inventory(ctx); err == nil {
					t.Fatal("cancelled inventory was accepted")
				}
			})
		})
	}
}
