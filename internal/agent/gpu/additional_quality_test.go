package gpu

import (
	agentruntime "aiseed.ai/aiseed/internal/agent/runtime"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVendorQualityMthreadsReplacementMappingFailure(t *testing.T) {
	p, host := mthreadsFixture(t)
	if _, err := p.Probe(t.Context()); err != nil {
		t.Fatal(err)
	}
	original := p.glob
	p.glob = func(pattern string) ([]string, error) {
		if pattern == "/sys/bus/pci/devices/"+host.bdfs[7]+"/drm/renderD*" {
			return nil, os.ErrPermission
		}
		return original(pattern)
	}
	injection := p.prepareDeviceInjection(t.Context(), []int{0}, agentruntime.TargetNamed("docker"))
	if injection.UnsupportedReason == "" {
		t.Fatalf("grant admitted despite missing replacement mapping: %+v", injection.Grant)
	}
}

func TestVendorQualityIluvatarRejectOutOfRangeSlot(t *testing.T) {
	raw, err := os.ReadFile("testdata/iluvatar-query-gpu-info.csv")
	if err != nil {
		t.Fatal(err)
	}
	raw = []byte(strings.Replace(string(raw), "00000000:1B:00.0", "00000000:1B:ff.0", 1))
	if cards, err := parseIluvatarInfo(string(raw)); err == nil {
		t.Fatalf("accepted invalid PCI slot: %+v", cards[0])
	}
}

func TestVendorQualityMetaXRejectOutOfRangeSlot(t *testing.T) {
	if cards, valid := validatedMetaXList("GPU#0 MXC550 0000:0f:ff.0 Available (UUID: GPU-a)\n"); valid {
		t.Fatalf("accepted invalid PCI slot: %+v", cards)
	}
}

func TestVendorQualityMooreThreadsSmokeUsesHostSymlinks(t *testing.T) {
	root := withHostRoot(t, "/usr/bin/mthreads-gmi")
	dir := filepath.Join(root, mooreThreadsLibDir)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "libmusa.so.5.2.0"), []byte("actual driver library"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("libmusa.so.5.2.0", filepath.Join(dir, "libmusa.so")); err != nil {
		t.Fatal(err)
	}
	p := &MooreThreadsProber{}
	if library, err := p.musaSmokeLibrary(); err != nil {
		t.Fatalf("valid host library unavailable: %v (%s)", err, library)
	}
}

func TestVendorQualityMooreThreadsRequiresEveryReplacementMapping(t *testing.T) {
	for _, tc := range []struct {
		name    string
		matches []string
		err     error
	}{
		{"permission", nil, os.ErrPermission},
		{"empty", nil, nil},
		{"ambiguous", []string{"/sys/class/drm/renderD135", "/sys/class/drm/renderD136"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, host := mthreadsFixture(t)
			if _, err := p.Probe(t.Context()); err != nil {
				t.Fatal(err)
			}
			original := p.glob
			p.glob = func(pattern string) ([]string, error) {
				if pattern == "/sys/bus/pci/devices/"+host.bdfs[7]+"/drm/renderD*" {
					return tc.matches, tc.err
				}
				return original(pattern)
			}
			inj := p.prepareDeviceInjection(t.Context(), []int{0}, agentruntime.TargetNamed("docker"))
			if inj.UnsupportedReason == "" || !inj.Grant.Empty() {
				t.Fatalf("incomplete replacement set admitted: %+v", inj)
			}
		})
	}
}

func TestVendorQualityMooreThreadsProductionGlobCannotOmitUnselectedCard(t *testing.T) {
	p, host := mthreadsFixture(t)
	inv, err := p.inventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	root := withHostRoot(t)
	p.glob = nil
	for i, bdf := range host.bdfs {
		paths := []string{fmt.Sprintf("/sys/class/misc/mtgpu.%d", i), fmt.Sprintf("/sys/bus/pci/devices/%s/misc/mtgpu.%d", bdf, i)}
		if i != 7 {
			paths = append(paths, fmt.Sprintf("/sys/bus/pci/devices/%s/drm/renderD%d", bdf, 128+i))
		}
		for _, path := range paths {
			if err := os.MkdirAll(filepath.Join(root, path), 0755); err != nil {
				t.Fatal(err)
			}
		}
	}
	if nodes, err := p.mooreThreadsManagedDevices(inv); err == nil {
		t.Fatalf("production glob silently omitted the unselected render node: %v", nodes)
	}
}

func TestVendorQualityPCIAddressSlotBoundsPreserveDomainWidths(t *testing.T) {
	raw, err := os.ReadFile("testdata/iluvatar-query-gpu-info.csv")
	if err != nil {
		t.Fatal(err)
	}
	for _, domain := range []string{"0000", "00000000", "10000", "12345678"} {
		for _, slot := range []string{"00", "1f", "20", "7f", "ff"} {
			t.Run(domain+":"+slot, func(t *testing.T) {
				bdf := domain + ":1b:" + slot + ".0"
				_, iluErr := parseIluvatarInfo(strings.Replace(string(raw), "00000000:1B:00.0", bdf, 1))
				_, mxValid := validatedMetaXList("GPU#0 MXC550 " + bdf + " Available (UUID: GPU-a)\n")
				valid := slot == "00" || slot == "1f"
				if (iluErr == nil) != valid || mxValid != valid {
					t.Fatalf("%s: Iluvatar err=%v MetaX valid=%v want valid=%v", bdf, iluErr, mxValid, valid)
				}
			})
		}
	}
}

func TestVendorQualityMooreThreadsLinkNamesResolveOnTheHost(t *testing.T) {
	root := withHostRoot(t)
	if err := os.MkdirAll(filepath.Join(root, "/opt/driver-links"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "/sys/bus/pci/devices"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/opt/driver-links", filepath.Join(root, "/sys/bus/pci/devices/0000:08:00.0")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/sys/bus/pci/drivers/mtgpu", filepath.Join(root, "/opt/driver-links/driver")); err != nil {
		t.Fatal(err)
	}
	p := &MooreThreadsProber{}
	if got, err := p.linkName("/sys/bus/pci/devices/0000:08:00.0/driver"); err != nil || got != "mtgpu" {
		t.Fatalf("host driver link = %q, %v", got, err)
	}
}
