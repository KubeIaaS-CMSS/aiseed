package gpu

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentruntime "aiseed.ai/aiseed/internal/agent/runtime"
)

func TestIluvatarGrantRequiresProbeBaseline(t *testing.T) {
	useIxsmi(t)
	p := newFakeIluvatarHost(t).prober()
	p.seen = cardBaseline{}
	if inj := p.prepareDeviceInjection([]int{3}, agentruntime.TargetNamed("docker")); inj.UnsupportedReason == "" || len(inj.Grant.Devices) != 0 {
		t.Fatalf("grant without baseline: %+v", inj)
	}
}

func TestIluvatarGrantChecksThePCIIdentityOfTheDeviceNode(t *testing.T) {
	useIxsmi(t)
	h := newFakeIluvatarHost(t)
	p := h.prober()
	if _, err := p.Probe(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.sysfs["/sys/class/iluvatar-sys/iluvatar3/device/uevent"] = "PCI_SLOT_NAME=0000:99:00.0\n"
	if inj := p.prepareDeviceInjection([]int{3}, agentruntime.TargetNamed("docker")); inj.UnsupportedReason == "" {
		t.Fatalf("grant for node attached to another PCI card: %+v", inj)
	}
}

func TestIluvatarInfoRejectsMissingAndInvalidIdentity(t *testing.T) {
	good := strings.Split(strings.TrimSpace(readIluvatarFixture(t, "iluvatar-query-gpu-info.csv")), "\n")[0]
	for _, raw := range []string{"", "\xff", strings.Replace(good, "00000000:1B:00.0", "bad", 1), strings.Replace(good, "32768", "-1", 1), strings.Replace(good, "0, Iluvatar", "-1, Iluvatar", 1), strings.Replace(good, "GPU-6dafae55-b361-5d63-8c98-5a9eab85580b", "", 1)} {
		if g, err := parseIluvatarInfo(raw); err == nil {
			t.Errorf("accepted invalid inventory %q: %+v", raw, g)
		}
	}
}

func TestIluvatarMetricsRejectChangedIdentityAfterProbe(t *testing.T) {
	bin := t.TempDir()
	info := filepath.Join(bin, "info.csv")
	metrics := filepath.Join(bin, "metrics.csv")
	if err := os.WriteFile(info, []byte(readIluvatarFixture(t, "iluvatar-query-gpu-info.csv")), 0600); err != nil {
		t.Fatal(err)
	}
	raw := readIluvatarFixture(t, "iluvatar-query-gpu-metrics.csv")
	raw = strings.Replace(raw, "GPU-6dafae55-b361-5d63-8c98-5a9eab85580b", "GPU-drift", 1)
	if err := os.WriteFile(metrics, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncase \"$1\" in\n--query-gpu=index,name,uuid*) /bin/cat '" + info + "';;\n*) /bin/cat '" + metrics + "';;\nesac\n"
	if err := os.WriteFile(filepath.Join(bin, "ixsmi"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	p := &IluvatarProber{hostRoot: t.TempDir()}
	if _, err := p.Probe(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := p.Metrics(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range got {
		if m.Index == 0 {
			t.Fatalf("drifted metric emitted: %+v", m)
		}
	}
}

func TestIluvatarMetricsRejectAmbiguousRows(t *testing.T) {
	row := strings.Split(strings.TrimSpace(readIluvatarFixture(t, "iluvatar-query-gpu-metrics.csv")), "\n")[0]
	for _, raw := range []string{row + "\n" + row, strings.Replace(row, "0, GPU", "-1, GPU", 1)} {
		if got, err := parseIluvatarMetrics(raw); err == nil {
			t.Errorf("accepted ambiguous metrics: %+v", got)
		}
	}
}

func TestIluvatarGrantRefusesForeignPCIVendor(t *testing.T) {
	useIxsmi(t)
	h := newFakeIluvatarHost(t)
	p := h.prober()
	if _, err := p.Probe(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.sysfs["/sys/bus/pci/devices/0000:20:00.0/vendor"] = "0x10de\n"
	if inj := p.prepareDeviceInjection([]int{3}, agentruntime.TargetNamed("docker")); inj.UnsupportedReason == "" {
		t.Fatalf("foreign PCI device granted: %+v", inj)
	}
}

func TestIluvatarMetricsRejectChangedPCIAfterProbe(t *testing.T) {
	bin := t.TempDir()
	info := filepath.Join(bin, "info.csv")
	metrics := filepath.Join(bin, "metrics.csv")
	if err := os.WriteFile(info, []byte(readIluvatarFixture(t, "iluvatar-query-gpu-info.csv")), 0600); err != nil {
		t.Fatal(err)
	}
	raw := readIluvatarFixture(t, "iluvatar-query-gpu-metrics.csv")

	if err := os.WriteFile(metrics, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncase \"$1\" in\n--query-gpu=index,name,uuid*) /bin/cat '" + info + "';;\n*) /bin/cat '" + metrics + "';;\nesac\n"
	if err := os.WriteFile(filepath.Join(bin, "ixsmi"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	p := &IluvatarProber{hostRoot: t.TempDir()}
	if _, err := p.Probe(context.Background()); err != nil {
		t.Fatal(err)
	}
	changed := strings.Replace(readIluvatarFixture(t, "iluvatar-query-gpu-info.csv"), "00000000:1B:00.0", "00000000:99:00.0", 1)
	if err := os.WriteFile(info, []byte(changed), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := p.Metrics(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range got {
		if m.Index == 0 {
			t.Fatalf("drifted metric emitted: %+v", m)
		}
	}
}
