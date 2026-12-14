package selfinstall

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestUninstallSystemdOverridesAllSearchPathsAndPrefixes(t *testing.T) {
	for _, unit := range []string{"aiseed.service", "aiseed-expose.service"} {
		for _, rootName := range []string{"etc", "run", "vendor"} {
			dirs := []string{unit + ".d", "service.d"}
			if unit == "aiseed-expose.service" {
				dirs = append(dirs, "aiseed-.service.d")
			}
			for _, dropin := range dirs {
				t.Run(unit+"/"+rootName+"/"+dropin, func(t *testing.T) {
					root := t.TempDir()
					roots := []string{filepath.Join(root, "etc"), filepath.Join(root, "run"), filepath.Join(root, "vendor")}
					dir := filepath.Join(root, rootName, dropin)
					if err := os.MkdirAll(dir, 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(dir, "override.conf"), []byte("[Service]\nExecStart=/other/service\n"), 0o644); err != nil {
						t.Fatal(err)
					}
					if err := CheckUninstallServiceOverrides(filepath.Join(roots[0], unit), roots...); err == nil {
						t.Fatal("effective systemd override accepted")
					}
				})
			}
		}
	}
}

func TestUninstallSystemdOverridesAdjacentAndUnsafeDirectories(t *testing.T) {
	for _, kind := range []string{"adjacent", "symlink", "file"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "custom", "aiseed.service")
			dir := path + ".d"
			if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "adjacent":
				if err := os.Mkdir(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "override.conf"), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				if err := os.Symlink(filepath.Join(root, "missing"), dir); err != nil {
					t.Fatal(err)
				}
			case "file":
				if err := os.WriteFile(dir, nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := CheckUninstallServiceOverrides(path, filepath.Join(root, "run")); err == nil {
				t.Fatal("unsafe override path accepted")
			}
		})
	}
}

func TestUninstallSystemdOverridesIgnoresUnrelatedAndNonConfigFiles(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"other.service.d/override.conf", "aiseed.service.d/README", "service.d/.ignored.conf"} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := CheckUninstallServiceOverrides(filepath.Join(root, "aiseed.service"), root); err != nil {
		t.Fatal(err)
	}
}

// Probe discovery through its actual default branch without inspecting or
// modifying any service on the host running the test.
func TestUninstallSystemdOverridesDefaultSearchStillInspectsEverySystemRoot(t *testing.T) {
	deps := NewDeps(io.Discard)
	if len(deps.SystemdUnitSearchDirs) != 0 {
		t.Fatal("production dependencies override systemd search paths")
	}
	expected := []string{
		"/isolated-units", "/etc/systemd/system.control", "/run/systemd/system.control",
		"/run/systemd/transient", "/run/systemd/generator.early", "/etc/systemd/system",
		"/etc/systemd/system.attached", "/run/systemd/system", "/run/systemd/system.attached",
		"/run/systemd/generator", "/usr/local/lib/systemd/system", "/usr/lib/systemd/system",
		"/lib/systemd/system", "/run/systemd/generator.late",
	}
	var inspected []string
	if err := checkUninstallServiceOverrides("/isolated-units/aiseed.service", deps.SystemdUnitSearchDirs, func(dir string) error {
		inspected = append(inspected, dir)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, root := range expected {
		want = append(want, filepath.Join(root, "aiseed.service.d"), filepath.Join(root, "service.d"))
	}
	if !slices.Equal(inspected, want) {
		t.Fatalf("inspected=%v, want=%v", inspected, want)
	}
	refusal := errors.New("fixture override prevents establishing ownership")
	for _, root := range expected {
		target := filepath.Join(root, "aiseed.service.d")
		err := checkUninstallServiceOverrides("/isolated-units/aiseed.service", nil, func(dir string) error {
			if dir == target {
				return refusal
			}
			return nil
		})
		if !errors.Is(err, refusal) {
			t.Fatalf("default path %s did not propagate override refusal: %v", target, err)
		}
	}
}
