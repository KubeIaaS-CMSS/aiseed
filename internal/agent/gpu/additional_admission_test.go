package gpu

import (
	"aiseed.ai/aiseed/internal/accelerator"
	agentruntime "aiseed.ai/aiseed/internal/agent/runtime"
	"aiseed.ai/aiseed/internal/proto"
	"testing"
)

func TestIluvatarAndMooreThreadsRejectWorkloadsWithoutAcceptanceEvidence(t *testing.T) {
	useIxsmi(t)
	musa, _ := mthreadsFixture(t)
	if _, err := musa.Probe(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, p := range []DriverAwareInjector{newFakeIluvatarHost(t).prober(), musa} {
		for _, driver := range accelerator.Runtimes() {
			inj := p.RuntimeInjectionForDriver([]int{0}, agentruntime.TargetNamed(driver))
			if inj.Failure == nil || inj.Failure.Code != proto.ErrorAcceleratorRuntimeUnsupported || len(inj.Grant.Devices) != 0 || len(inj.Mounts) != 0 {
				t.Errorf("%T on %s admitted without acceptance evidence: %+v", p, driver, inj)
			}
		}
	}
}
