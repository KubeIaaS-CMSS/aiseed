package gpu

import (
	"testing"

	"aiseed.ai/aiseed/internal/accelerator"
)

// MetaX is registered before NVIDIA and answers as soon as mx-smi lists a
// card, so a host that carries both a stale mx-smi and real NVIDIA cards
// would otherwise be reported as MetaX and lose the cards it runs workloads
// on. The automatic choice belongs to the workload vendor whose cards are
// physically on the bus, and to MetaX when no such card is there to be found.
func TestMetaXAutomaticSelectionYieldsToPhysicalWorkloadVendors(t *testing.T) {
	metax := &choiceTestProber{vendor: accelerator.VendorMetaX, available: true}
	nvidia := &choiceTestProber{vendor: accelerator.VendorNVIDIA, available: true}
	nvidiaFailed := &choiceTestProber{vendor: accelerator.VendorNVIDIA}
	unknown := &choiceTestProber{vendor: "no-such-vendor", available: true}

	name := func(p Prober) string {
		if p == nil {
			return "none"
		}
		return p.Vendor()
	}

	for _, tc := range []struct {
		name    string
		probers []Prober
		onBus   func(string) bool
		want    Prober
	}{
		{
			"MetaX answers beside a working NVIDIA card",
			[]Prober{metax, nvidia},
			func(v string) bool { return v == accelerator.VendorNVIDIA },
			nvidia,
		},
		{
			"MetaX answers beside an NVIDIA card whose driver failed",
			[]Prober{metax, nvidiaFailed},
			func(v string) bool { return v == accelerator.VendorNVIDIA },
			nvidiaFailed,
		},
		{
			"only MetaX cards on the bus",
			[]Prober{metax, nvidia},
			func(v string) bool { return v == accelerator.VendorMetaX },
			metax,
		},
		{
			"no PCI facts, as in a container",
			[]Prober{metax, nvidia},
			func(string) bool { return false },
			metax,
		},
		{
			"a vendor this build does not know keeps the registered order",
			[]Prober{unknown, nvidia},
			func(v string) bool { return v == accelerator.VendorNVIDIA },
			unknown,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := firstAvailableWithBus(tc.probers, tc.onBus); got != tc.want {
				t.Fatalf("automatic choice = %s, want %s", name(got), name(tc.want))
			}
		})
	}

	// An operator's choice is the operator's: it is never yielded.
	if got := chosenProber([]Prober{metax, nvidia}, accelerator.VendorMetaX); got != metax {
		t.Fatalf("explicit MetaX choice = %s, want %s", name(got), name(metax))
	}
}

func TestMetaXUnavailableDoesNotDisplacePhysicalWorkloadVendors(t *testing.T) {
	for _, workload := range []string{accelerator.VendorAMD, accelerator.VendorNVIDIA} {
		t.Run(workload, func(t *testing.T) {
			metax := &choiceTestProber{vendor: accelerator.VendorMetaX}
			working := &choiceTestProber{vendor: workload, available: true}
			bothOnBus := func(v string) bool { return v == accelerator.VendorMetaX || v == workload }
			if got := firstAvailableWithBus([]Prober{metax, working}, bothOnBus); got != working {
				t.Fatalf("failed monitoring-only vendor displaced working %s: %v", workload, got)
			}
		})
	}
}

func TestMetaXFailedInventoryOnMixedPhysicalBusKeepsAMD(t *testing.T) {
	root := t.TempDir()
	writeBusCard(t, root, "0000:43:00.0", "0x1002", "0x150e", "0x038000", "amdgpu")
	writeAMDCensusCompute(t, root)
	writeBusCard(t, root, "0000:0f:00.0", "0x9999", "0x4000", "0x038000", "maca")
	onBus, _ := pciBusVendors(root)
	if !onBus(accelerator.VendorAMD) || !onBus(accelerator.VendorMetaX) {
		t.Fatal("mixed PCI fixture did not expose both physical vendors")
	}
	failed := &choiceTestProber{vendor: accelerator.VendorMetaX}
	amd := &choiceTestProber{vendor: accelerator.VendorAMD, available: true}
	if got := firstAvailableWithBus([]Prober{failed, amd}, onBus); got != amd {
		t.Fatalf("failed MetaX displaced physical AMD: %v", got)
	}
}

func TestMetaXPolicyKeepsUnknownNativeFallbackPriority(t *testing.T) {
	failed := &choiceTestProber{vendor: "external-prober"}
	amd := &choiceTestProber{vendor: accelerator.VendorAMD, available: true}
	if got := firstAvailableWithBus([]Prober{failed, amd}, func(v string) bool { return v == failed.vendor }); got != failed {
		t.Fatalf("unknown native fallback priority changed: %v", got)
	}
}
