package gpu

import (
	agentruntime "aiseed.ai/aiseed/internal/agent/runtime"
	"encoding/json"
	"strings"
	"testing"
)

func TestMooreThreadsVisibleDevicesFollowTheRuntimesDeviceView(t *testing.T) {
	// The fixture's addresses in ascending order, which is the host's own
	// enumeration under MUSA_DEVICE_ORDER=PCI_BUS_ID:
	//   0000:08 0000:09 0000:0e 0000:11 0000:32 0000:38 0000:3b 0000:3c
	//        0       1       2       3       4       5       6       7
	for _, tc := range []struct {
		runtime string
		want    string
	}{
		{"docker", "0,1"},
		{"nerdctl", "0,1"},
		{"udocker", "3,5"},
	} {
		t.Run(tc.runtime, func(t *testing.T) {
			p, _ := mthreadsFixture(t)
			if _, err := p.Probe(t.Context()); err != nil {
				t.Fatal(err)
			}
			inj := p.prepareDeviceInjection(t.Context(), []int{5, 3}, agentruntime.TargetNamed(tc.runtime))
			if inj.UnsupportedReason != "" {
				t.Fatalf("injection refused: %s", inj.UnsupportedReason)
			}
			if got := inj.Env["MUSA_VISIBLE_DEVICES"]; got != tc.want {
				t.Errorf("MUSA_VISIBLE_DEVICES = %q, want %q for a %s container", got, tc.want, tc.runtime)
			}
			// Either way the grant names the same two cards' nodes, in
			// ascending PCI order, and the ordinals read in that order.
			want := []string{"/dev/dri/renderD131", "/dev/mtgpu.3", "/dev/dri/renderD133", "/dev/mtgpu.5"}
			if len(inj.Grant.Devices) != len(want) {
				t.Fatalf("granted %d device nodes, want %d", len(inj.Grant.Devices), len(want))
			}
			for i, path := range want {
				if inj.Grant.Devices[i].Path != path {
					t.Errorf("device %d is %s, want %s", i, inj.Grant.Devices[i].Path, path)
				}
			}
		})
	}
}

// A host view's ordinals are the host's own, so granting every card has to
// produce every host index rather than a count that happens to match.
func TestMooreThreadsHostViewNamesEveryCardsHostOrdinal(t *testing.T) {
	p, _ := mthreadsFixture(t)
	if _, err := p.Probe(t.Context()); err != nil {
		t.Fatal(err)
	}
	inj := p.prepareDeviceInjection(t.Context(), []int{7, 6, 5, 4, 3, 2, 1, 0}, agentruntime.TargetNamed("udocker"))
	if inj.UnsupportedReason != "" {
		t.Fatalf("injection refused: %s", inj.UnsupportedReason)
	}
	if got := inj.Env["MUSA_VISIBLE_DEVICES"]; got != "0,1,2,3,4,5,6,7" {
		t.Errorf("MUSA_VISIBLE_DEVICES = %q, want every host ordinal in PCI order", got)
	}
}

func TestMooreThreadsHostViewRefusesIncompleteEnumeration(t *testing.T) {
	for _, damage := range []func(string) string{
		func(raw string) string {
			return strings.Replace(raw, `"Attached GPUs": "8"`, `"Attached GPUs": "9"`, 1)
		},
		func(raw string) string {
			return strings.Replace(raw, "6366c688-403f-0f20-0c29-2a9676143672", "invalid", 1)
		},
	} {
		p, host := mthreadsFixture(t)
		if _, err := p.Probe(t.Context()); err != nil {
			t.Fatal(err)
		}
		host.answer = damage(host.answer)
		inj := p.prepareDeviceInjection(t.Context(), []int{3}, agentruntime.TargetNamed("udocker"))
		if inj.UnsupportedReason == "" {
			t.Fatalf("host-view grant guessed ordinal from incomplete enumeration: %+v", inj)
		}
	}
}

func TestMooreThreadsGrantedViewRefusesIncompleteInventory(t *testing.T) {
	p, host := mthreadsFixture(t)
	if _, err := p.Probe(t.Context()); err != nil {
		t.Fatal(err)
	}
	host.answer = strings.Replace(host.answer, `"Attached GPUs": "8"`, `"Attached GPUs": "9"`, 1)
	if inj := p.prepareDeviceInjection(t.Context(), []int{3}, agentruntime.TargetNamed("docker")); inj.UnsupportedReason == "" {
		t.Fatalf("incomplete inventory granted: %+v", inj)
	}
}

func TestMooreThreadsProbeRejectsEmptyOrInvalidText(t *testing.T) {
	for _, damage := range []func(string) string{
		func(string) string { return `{}` },
		func(raw string) string { return strings.Replace(raw, "MTT S4000", "MTT \xffS4000", 1) },
	} {
		p, host := mthreadsFixture(t)
		host.answer = damage(host.answer)
		if cards, err := p.Probe(t.Context()); err == nil {
			t.Fatalf("invalid inventory accepted: %+v", cards)
		}
	}
}

func TestMooreThreadsRejectsDamagedInventoryBeforeGrantingAnotherCard(t *testing.T) {
	for _, tc := range []struct {
		name   string
		damage func(*mthreadsInventory)
	}{
		{"invalid BDF", func(inv *mthreadsInventory) { inv.Cards[0].PCI.BusID = "invalid" }},
		{"out of range PCI slot 20", func(inv *mthreadsInventory) { inv.Cards[0].PCI.BusID = "0000:08:20.0" }},
		{"out of range PCI slot ff", func(inv *mthreadsInventory) { inv.Cards[0].PCI.BusID = "0000:08:ff.0" }},
		{"duplicate BDF", func(inv *mthreadsInventory) { inv.Cards[0].PCI.BusID = inv.Cards[1].PCI.BusID }},
		{"invalid index", func(inv *mthreadsInventory) { inv.Cards[0].Index = "-1" }},
		{"duplicate index", func(inv *mthreadsInventory) { inv.Cards[0].Index = inv.Cards[1].Index }},
		{"duplicate UUID", func(inv *mthreadsInventory) { inv.Cards[0].UUID = inv.Cards[1].UUID }},
		{"incomplete rows", func(inv *mthreadsInventory) { inv.Attached = "9" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, host := mthreadsFixture(t)
			if _, err := p.Probe(t.Context()); err != nil {
				t.Fatal(err)
			}
			var inv mthreadsInventory
			if err := json.Unmarshal([]byte(host.answer), &inv); err != nil {
				t.Fatal(err)
			}
			tc.damage(&inv)
			raw, err := json.Marshal(inv)
			if err != nil {
				t.Fatal(err)
			}
			host.answer = string(raw)
			if _, err := p.inventory(t.Context()); err == nil {
				t.Error("damaged inventory accepted instead of rejecting the entire table")
			}
			grant := p.prepareDeviceInjection(t.Context(), []int{3}, agentruntime.TargetNamed("docker"))
			if grant.UnsupportedReason == "" || len(grant.Grant.Devices) != 0 || len(grant.Grant.Replaces.Devices) != 0 {
				t.Errorf("damaged unselected card allowed a partial grant: %+v", grant)
			}
		})
	}
}
