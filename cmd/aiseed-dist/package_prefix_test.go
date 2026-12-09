package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// packageScratch copies scripts/package_release.sh into a scratch repository
// with the license files it packs, and puts a stand-in make first on PATH
// that records its arguments and writes the server binary it was asked for,
// so the packaging runs without building anything.
func packageScratch(t *testing.T) (repo, makeLog string, env []string) {
	t.Helper()
	script, err := os.ReadFile(filepath.Join("..", "..", "scripts", "package_release.sh"))
	if err != nil {
		t.Fatal(err)
	}
	repo = t.TempDir()
	stubs := t.TempDir()
	makeLog = filepath.Join(t.TempDir(), "make.log")
	files := map[string]string{
		filepath.Join(repo, "scripts", "package_release.sh"):                 string(script),
		filepath.Join(repo, "LICENSE"):                                       "license",
		filepath.Join(repo, "NOTICE"):                                        "notice",
		filepath.Join(repo, "LICENSES", "talloc.txt"):                        "talloc",
		filepath.Join(repo, "victoria", "vm", "victoria-metrics-prod-amd64"): "metrics binary fixture",
		filepath.Join(repo, "victoria", "vl", "victoria-logs-prod-amd64"):    "logs binary fixture",
		filepath.Join(repo, "victoria", "manifest.txt"):                      "victoria manifest fixture",
		filepath.Join(repo, "victoria", "LICENSE"):                           "victoria license fixture",
		// The target is the last argument: server-<os>-<arch>-prebuilt-ui.
		filepath.Join(stubs, "make"): "#!/bin/sh\necho \"$@\" >> " + makeLog + "\n" +
			"for target; do :; done\nplatform=${target#server-}; platform=${platform%-prebuilt-ui}\n" +
			"mkdir -p bin && printf 'binary %s\\n' \"$platform\" > \"bin/aiseed-$platform\"\n",
	}
	for path, body := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	env = append(os.Environ(), "PATH="+stubs+string(os.PathListSeparator)+os.Getenv("PATH"),
		"AISEED_RELEASE_CHANNEL=nightly", "AISEED_RELEASE_ID=abc123", "AISEED_BUILD_COMMIT=0123456789abcdef",
		"AISEED_BUILT_AT=2026-11-16T00:00:00Z", "AISEED_RELEASE_OSES=linux", "AISEED_RELEASE_ARCHES=amd64",
		"AISEED_DIST_DIR="+filepath.Join(repo, "dist"), "TMPDIR="+t.TempDir())
	return repo, makeLog, env
}

func tarMembers(t *testing.T, path string) map[string]string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	members := map[string]string{}
	reader := tar.NewReader(gz)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return members
		}
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(reader)
		members[header.Name] = string(body)
	}
}

// Another edition builds its own main package and names its packages after
// itself, while the binary inside stays aiseed.
func TestPackageReleaseWithAnotherPrefixAndServerPackage(t *testing.T) {
	repo, makeLog, env := packageScratch(t)
	cmd := exec.Command("sh", filepath.Join(repo, "scripts", "package_release.sh"))
	cmd.Env = append(env, "AISEED_SERVER_PKG=example.com/acme/cmd/aiseed-acme", "AISEED_PACKAGE_PREFIX=aiseed-acme")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("package: %v\n%s", err, out)
	}
	made, _ := os.ReadFile(makeLog)
	if !strings.Contains(string(made), "SERVER_PKG=example.com/acme/cmd/aiseed-acme server-linux-amd64-prebuilt-ui") {
		t.Fatalf("make was asked = %q", made)
	}
	dist := filepath.Join(repo, "dist")
	members := tarMembers(t, filepath.Join(dist, "aiseed-acme-abc123-linux-amd64.tar.gz"))
	if members["aiseed-acme-abc123-linux-amd64/aiseed"] != "binary linux-amd64\n" {
		t.Fatalf("members = %v", members)
	}
	const root = "aiseed-acme-abc123-linux-amd64/victoria/"
	for path, want := range map[string]string{
		"vm/victoria-metrics-prod-amd64": "metrics binary fixture",
		"vl/victoria-logs-prod-amd64":    "logs binary fixture",
		"manifest.txt":                   "victoria manifest fixture",
		"LICENSE":                        "victoria license fixture",
	} {
		if got := members[root+path]; got != want {
			t.Errorf("packaged %s = %q, want %q", path, got, want)
		}
	}
	if notes := members["aiseed-acme-abc123-linux-amd64/INSTALL.txt"]; !strings.Contains(notes, "upgrade --archive aiseed-acme-<release>-linux-amd64.tar.gz") {
		t.Fatalf("INSTALL.txt = %q", notes)
	}
	sums, _ := os.ReadFile(filepath.Join(dist, "SHA256SUMS"))
	release, _ := os.ReadFile(filepath.Join(dist, "release.json"))
	if !strings.Contains(string(sums), "  aiseed-acme-abc123-linux-amd64.tar.gz") || !strings.Contains(string(release), `"name": "aiseed-acme-abc123-linux-amd64.tar.gz"`) {
		t.Fatalf("SHA256SUMS = %q\nrelease.json = %s", sums, release)
	}
	// aiseed-dist reads the same names back under the same prefix: the
	// release id, and the directory as adopt checks a published release.
	var out, errOut bytes.Buffer
	if code := run([]string{"release-id", "-dist", dist, "-prefix", "aiseed-acme"}, nil, &out, &errOut); code != 0 || out.String() != "abc123\n" {
		t.Fatalf("release-id = %d %q %s", code, out.String(), errOut.String())
	}
	out.Reset()
	if code := run([]string{"adopt", "-dir", dist, "-release-id", "abc123", "-prefix", "aiseed-acme"}, nil, &out, &errOut); code != 0 || out.String() != "2026-11-16T00:00:00Z\n" {
		t.Fatalf("adopt = %d %q %s", code, out.String(), errOut.String())
	}
}

// Without the parameters the packages are the community ones, as before.
func TestPackageReleaseDefaultsToTheCommunityPackage(t *testing.T) {
	repo, makeLog, env := packageScratch(t)
	cmd := exec.Command("sh", filepath.Join(repo, "scripts", "package_release.sh"))
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("package: %v\n%s", err, out)
	}
	made, _ := os.ReadFile(makeLog)
	if !strings.Contains(string(made), "SERVER_PKG=./cmd/aiseed ") {
		t.Fatalf("make was asked = %q", made)
	}
	if _, id, err := findArchives(filepath.Join(repo, "dist"), "", ""); err != nil || id != "abc123" {
		t.Fatalf("findArchives = %q, %v", id, err)
	}
}

func TestPackageReleaseRefusesABadPrefix(t *testing.T) {
	for _, prefix := range []string{"../x", "Aiseed", "-x", "gpu works"} {
		repo, makeLog, env := packageScratch(t)
		cmd := exec.Command("sh", filepath.Join(repo, "scripts", "package_release.sh"))
		cmd.Env = append(env, "AISEED_PACKAGE_PREFIX="+prefix)
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 2 || !strings.Contains(string(out), "invalid package prefix") {
			t.Fatalf("prefix %q: err=%v output=%q", prefix, err, out)
		}
		if _, err := os.Stat(makeLog); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("prefix %q: a refused prefix built something", prefix)
		}
	}
}
