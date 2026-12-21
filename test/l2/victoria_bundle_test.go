//go:build multiproc

package l2

import (
	"bufio"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type releaseFile struct {
	name string
	data []byte
	mode int64
}

// Real install/upgrade scenarios need the same bundled children as a release.
// Seeding the database or server.yaml would change first-install password and
// adoption behavior, so both the source tree and release archive carry the
// manifest-verified Linux executables instead.
func installationVictoriaMembers(t *testing.T) []releaseFile {
	t.Helper()
	if runtime.GOOS != "linux" {
		if os.Getenv("AISEED_TEST_STRICT") == "1" {
			t.Fatal("installation scenarios require the Linux Victoria executables in victoria/ (strict mode)")
		}
		t.Skip("installation scenarios require the Linux Victoria executables; run make test-l2 on Linux")
	}
	f, err := os.Open(filepath.Join(repoRoot(), "victoria", "manifest.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var members []releaseFile
	seen := map[string]bool{}
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 5 {
			t.Fatalf("invalid Victoria manifest line: %q", line)
		}
		kind, name, sum := fields[0], fields[1], fields[2]
		if !strings.HasSuffix(name, "-"+runtime.GOARCH) {
			continue
		}
		if (kind != "vm" && kind != "vl") || seen[kind] || filepath.Base(name) != name {
			t.Fatalf("unexpected Victoria manifest member: %q", line)
		}
		path := filepath.Join(repoRoot(), "victoria", kind, name)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("prepare the release's Victoria bundle with make fetch-victoria: %v", err)
		}
		if actual := fmt.Sprintf("%x", sha256.Sum256(data)); actual != sum {
			t.Fatalf("Victoria member %s checksum %s, manifest %s; run make fetch-victoria", name, actual, sum)
		}
		seen[kind] = true
		members = append(members, releaseFile{name: "victoria/" + kind + "/" + name, data: data, mode: 0o755})
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if !seen["vm"] || !seen["vl"] {
		t.Fatalf("Victoria manifest has no complete bundle for linux/%s", runtime.GOARCH)
	}
	license, err := os.ReadFile(filepath.Join(repoRoot(), "victoria", "LICENSE"))
	if err != nil {
		t.Fatal(err)
	}
	return append(members, releaseFile{name: "victoria/LICENSE", data: license, mode: 0o644})
}

func stageInstallationVictoria(t *testing.T, binary string) {
	t.Helper()
	for _, member := range installationVictoriaMembers(t) {
		path := filepath.Join(filepath.Dir(binary), filepath.FromSlash(member.name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, member.data, os.FileMode(member.mode)); err != nil {
			t.Fatal(err)
		}
	}
}
