package selfinstall

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// installVictoriaBinaries copies the bundled VictoriaMetrics and VictoriaLogs
// binaries from the release archive's victoria/ directory into the install's
// DataDir/victoria-bin/ (ADR 0087). It uses a temp+rename so a running ELF is
// not hit with ETXTBSY.
//
// The source binaries carry a platform suffix (e.g.
// victoria-metrics-prod-amd64); the installed copies are renamed to strip it
// (victoria-metrics, victoria-logs) so the server finds them by a stable name
// regardless of arch.
//
// The release archive unpacks victoria/ next to the binary the operator runs
// install from (typically ~/aiseed-<version>-linux-<arch>/), not next to the
// installed one, so the running executable's directory is the primary source;
// the install directory is the fallback for flows that stage the tree there.
// When no such directory exists, this is a no-op (the server falls back to
// requiring an external endpoint).
func (i *Installer) installVictoriaBinaries(ctx context.Context) error {
	srcDir, ok := i.victoriaSourceDir()
	if !ok {
		return nil
	}
	return i.installVictoriaFrom(ctx, srcDir)
}

// installStagedVictoria installs the victoria/ tree an upgrade unpacked next
// to its staged binary (stageUpgradeBinary). A release without the tree — a
// dev build, an older package — is a no-op: the installed VM/VL binaries keep
// running as they are.
func (i *Installer) installStagedVictoria(ctx context.Context) error {
	srcDir := i.stagedVictoriaDir()
	if !fileExists(srcDir) {
		return nil
	}
	return i.installVictoriaFrom(ctx, srcDir)
}

// installVictoriaFrom copies the VM/VL binaries for this host's architecture
// from a release archive's victoria/ tree into the install's
// DataDir/victoria-bin/ (ADR 0087). It uses a temp+rename so a running ELF is
// not hit with ETXTBSY.
//
// The source binaries carry a platform suffix (e.g.
// victoria-metrics-prod-amd64); the installed copies are renamed to strip it
// (victoria-metrics, victoria-logs) so the server finds them by a stable name
// regardless of arch.
func (i *Installer) installVictoriaFrom(ctx context.Context, srcDir string) error {
	arch := runtime.GOARCH
	if arch == "" {
		return nil
	}
	binDir := i.layout.VictoriaBinDir()
	if err := os.MkdirAll(binDir, dirMode); err != nil {
		return fmt.Errorf("create victoria-bin dir: %w", err)
	}
	// Copy VM and VL binaries for this arch, renaming to strip the suffix.
	binaries := []struct {
		srcName string // name in the release archive
		dstName string // installed name (no arch suffix)
	}{
		{"victoria-metrics-prod-" + arch, "victoria-metrics"},
		{"victoria-logs-prod-" + arch, "victoria-logs"},
	}
	for _, bin := range binaries {
		// The source archive layout is victoria/vm/<name> and victoria/vl/<name>.
		kindDir := "vm"
		if bin.dstName == "victoria-logs" {
			kindDir = "vl"
		}
		src := filepath.Join(srcDir, kindDir, bin.srcName)
		if !fileExists(src) {
			continue // not every release ships every arch
		}
		dst := filepath.Join(binDir, bin.dstName)
		if err := i.copyInstalled(ctx, src, dst, binaryMode); err != nil {
			return fmt.Errorf("install %s: %w", bin.dstName, err)
		}
	}
	// Copy the upstream LICENSE alongside the binaries.
	if lic := filepath.Join(srcDir, "LICENSE"); fileExists(lic) {
		dst := filepath.Join(binDir, "VICTORIA-LICENSE")
		if err := i.copyInstalled(ctx, lic, dst, 0o644); err != nil {
			i.io.Warn("warning: could not copy VictoriaMetrics LICENSE: %s", err)
		}
	}
	return nil
}

// victoriaSourceDir locates the release archive's victoria/ directory. The
// archive is unpacked next to the running binary, so the executable's
// directory is tried first; the install directory is the fallback. The second
// return is false when neither holds a victoria/ directory (a dev build).
func (i *Installer) victoriaSourceDir() (string, bool) {
	if self, err := i.selfPath(); err == nil {
		if dir := filepath.Join(filepath.Dir(self), "victoria"); fileExists(dir) {
			return dir, true
		}
	}
	dir := filepath.Join(i.layout.Dir, "victoria")
	return dir, fileExists(dir)
}
