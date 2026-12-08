//go:build linux

package store

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"aiseed.ai/aiseed/internal/securefile"
	"aiseed.ai/aiseed/internal/server/bus"
)

// aclXattrBytes encodes an ACL version 2 xattr: owner, group and other around
// the given named entries, in the order the kernel requires (tag, then id).
func aclXattrBytes(entries [][3]uint32) []byte {
	data := binary.LittleEndian.AppendUint32(nil, 2)
	for _, e := range entries {
		data = binary.LittleEndian.AppendUint16(data, uint16(e[0]))
		data = binary.LittleEndian.AppendUint16(data, uint16(e[1]))
		data = binary.LittleEndian.AppendUint32(data, e[2])
	}
	return data
}

// databaseNamedUserACL grants one named user read access to the database,
// which is what the trusted-group policy must refuse.
func databaseNamedUserACL(uid uint32) []byte {
	all := ^uint32(0)
	return aclXattrBytes([][3]uint32{{1, 7, all}, {2, 4, uid}, {4, 7, all}, {16, 7, all}, {32, 0, all}})
}

// namedACLUser is the uid a fixture grants access to; it skips a test where no
// named entry can be stored at all.
//
// 65534 (nobody) is the portable "some other user", but an agent inside a user
// namespace that leaves it unmapped gets EINVAL for the whole ACL before any
// file exists, where the same ACL naming the owner's own uid is accepted: the
// policy under test reacts to a named entry, not to which user it names, and
// the owner's uid always maps. A filesystem without ACL support answers EINVAL
// for the base entries alone, so that is asked first and skipped on its own.
// AISEED_TEST_STRICT=1 keeps that skip a failure, as the other ACL fixtures
// here do; the substituted uid is still a passing test.
func namedACLUser(t *testing.T, dir string) uint32 {
	t.Helper()
	all := ^uint32(0)
	strict := os.Getenv("AISEED_TEST_STRICT") == "1"
	unsupported := func(err error) bool {
		return errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS)
	}
	base := aclXattrBytes([][3]uint32{{1, 7, all}, {4, 5, all}, {32, 4, all}})
	if err := unix.Setxattr(dir, "system.posix_acl_default", base, 0); err != nil {
		if !strict && unsupported(err) {
			t.Skip("filesystem does not support POSIX ACLs")
		}
		t.Fatalf("ACL support probe failed: %v", err)
	}
	_ = unix.Removexattr(dir, "system.posix_acl_default")
	for _, uid := range []uint32{65534, uint32(os.Getuid())} {
		err := unix.Setxattr(dir, "system.posix_acl_default", databaseNamedUserACL(uid), 0)
		if err == nil {
			_ = unix.Removexattr(dir, "system.posix_acl_default")
			return uid
		}
		if unsupported(err) {
			continue
		}
		t.Fatalf("named-user ACL for uid %d: %v", uid, err)
	}
	if !strict {
		t.Skip("filesystem cannot store a named-user ACL")
	}
	t.Fatal("filesystem cannot store a named-user ACL")
	return 0
}

func TestTrustedGroupDatabaseRejectsACLBeforeFileCreation(t *testing.T) {
	for _, attribute := range []string{"system.posix_acl_default", "system.posix_acl_access"} {
		t.Run(attribute, func(t *testing.T) {
			dir := t.TempDir()
			uid := namedACLUser(t, dir)
			if err := unix.Setxattr(dir, attribute, databaseNamedUserACL(uid), 0); err != nil {
				t.Fatal(err)
			}
			policy, err := securefile.TrustedGroup(os.Getgid())
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "custom.db")
			s, err := Open(path, bus.New(), policy)
			if s != nil {
				s.Close()
			}
			if err == nil || !strings.Contains(err.Error(), "ACL") {
				t.Errorf("unsafe native SQLite creation accepted: %v", err)
			}
			for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
				if _, statErr := os.Stat(path + suffix); !errors.Is(statErr, os.ErrNotExist) {
					t.Errorf("created database or sidecar before ACL refusal: %s %v", suffix, statErr)
				}
			}
			if _, err := unix.Getxattr(dir, attribute, nil); err != nil {
				t.Fatalf("parent ACL was changed: %v", err)
			}
		})
	}
}
