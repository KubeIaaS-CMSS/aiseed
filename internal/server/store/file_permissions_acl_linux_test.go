//go:build linux

package store

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"aiseed.ai/aiseed/internal/securefile"
	"aiseed.ai/aiseed/internal/server/bus"
)

func TestOwnerDatabaseRetainsSafeInheritedACLWithoutGrantingGroupAccess(t *testing.T) {
	dir := t.TempDir()
	// A default named-user ACL is inherited with mask000 by mode0600
	// files. It grants no extra access under the owner-only policy.
	uid := namedACLUser(t, dir)
	all := ^uint32(0)
	acl := aclXattrBytes([][3]uint32{{1, 7, all}, {2, 6, uid}, {4, 7, all}, {16, 6, all}, {32, 0, all}})
	if err := unix.Setxattr(dir, "system.posix_acl_default", acl, 0); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "management.db")
	s, err := Open(path, bus.New())
	if err != nil {
		t.Fatalf("safe owner-only inherited ACL must remain usable: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	for _, suffix := range []string{"", "-wal", "-shm"} {
		info, err := os.Stat(path + suffix)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != securefile.OwnerMode {
			t.Fatalf("%s mode=%#o, want0600", suffix, info.Mode().Perm())
		}
	}
	assertSQLiteStoreLocks(t, path, "owner-only inherited ACL")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	group, err := securefile.TrustedGroup(os.Getegid())
	if err != nil {
		t.Fatal(err)
	}
	if other, err := Open(path, bus.New(), group); err == nil {
		_ = other.Close()
		t.Fatal("inherited named-user ACL must not be reactivated by granting group access")
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != securefile.OwnerMode {
		t.Fatalf("rejected group policy changed owner-only protection: %v %v", info, err)
	}
}
