package storagemount

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/proto"
)

// A successful trial is insufficient if its plain unmount fails: the old
// mount stays available, and the owned scratch mount survives restart for retry.
func TestRemountTrialCleanupFailurePreservesOldMountAndRetries(t *testing.T) {
	for _, mode := range []string{"failure", "timeout", "guard_timeout"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t)
			e.h.exports["nas:/models"] = fakeExport{}
			var trialUnmounts atomic.Int32
			var fail atomic.Bool
			fail.Store(true)
			release := make(chan struct{})
			defer close(release)
			options := func(o *Options) {
				o.StateFile = e.path("mounts.json")
				o.MountTimeout = 40 * time.Millisecond
				o.CallTimeout = 20 * time.Millisecond
				o.Runner = func(ctx context.Context, name string, args ...string) ([]byte, error) {
					if name == "umount" && len(args) == 1 && strings.HasPrefix(args[0], filepath.Join(e.dir, "probe")+string(filepath.Separator)) && fail.Load() {
						trialUnmounts.Add(1)
						switch mode {
						case "timeout":
							<-ctx.Done()
							return nil, ctx.Err()
						case "guard_timeout":
							<-release
						default:
							return []byte("target is busy"), exitErr{32}
						}
					}
					return e.h.run(ctx, name, args...)
				}
			}
			m := e.manager(options)
			sp := e.nfsSpec(1, "models", "nas:/models")
			one(t, m, sp)
			sp.MountOptions = "vers=4.1"
			started := time.Now()
			_, err := m.Remount(context.Background(), sp, openHold)
			if remountCode(t, err) != proto.ErrorStorageRemountProbeFailed {
				t.Fatalf("cleanup refusal: %v", err)
			}
			if time.Since(started) > time.Second {
				t.Fatal("cleanup refusal was not bounded")
			}
			mounts := e.h.mountList()
			if len(mounts) != 2 {
				t.Fatalf("want old and tracked scratch mounts: %+v", mounts)
			}
			for _, mt := range mounts {
				if mt.path == sp.Path && mt.opts != "rw,noatime" {
					t.Fatalf("old mount changed: %+v", mt)
				}
			}
			m.mu.Lock()
			owned := len(m.mounted)
			m.mu.Unlock()
			if owned != 2 {
				t.Fatalf("scratch ownership lost: %d records", owned)
			}
			fail.Store(false)
			// Retry on the same manager while a command remains blocked must not
			// start a second umount for that scratch path.
			if mode == "guard_timeout" {
				one(t, m, sp)
				if len(e.h.mountList()) != 2 || trialUnmounts.Load() != 1 {
					t.Fatal("blocked cleanup was retried concurrently")
				}
				release <- struct{}{}
				eventually(t, "late trial unmount", func() bool { return len(e.h.mountList()) == 1 })
			}
			restarted := e.manager(options)
			one(t, restarted, sp)
			if mounts = e.h.mountList(); len(mounts) != 1 || mounts[0].path != sp.Path || mounts[0].opts != "rw,noatime" {
				t.Fatalf("retry disturbed original mount: %+v", mounts)
			}
			if leftovers := probeLeftovers(e); len(leftovers) != 0 {
				t.Fatalf("scratch directories remain after retry: %v", leftovers)
			}
			restarted.mu.Lock()
			defer restarted.mu.Unlock()
			if len(restarted.mounted) != 1 {
				t.Fatalf("scratch record remains: %+v", restarted.mounted)
			}
		})
	}
}
