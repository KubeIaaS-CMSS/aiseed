package accelerator

import "testing"

func TestAdditionalAcceleratorsUseNativeRuntimeIdentity(t *testing.T) {
	for _, tc := range []struct{ label, framework, vendor string }{
		{"Iluvatar MR-V100", "corex", "iluvatar"},
		{"Moore Threads MTT S4000", "musa", "mthreads"},
		{"MetaX MXC550", "maca", "metax"},
	} {
		if got := NormalizeVendor(tc.label); got != tc.vendor {
			t.Errorf("NormalizeVendor(%q) = %q, want %q", tc.label, got, tc.vendor)
		}
		if got := FrameworkVendor(tc.framework); got != tc.vendor {
			t.Errorf("FrameworkVendor(%q) = %q, want %q", tc.framework, got, tc.vendor)
		}
	}
}

func TestAdditionalVendorsDoNotOfferUnverifiedWorkloadFeatures(t *testing.T) {
	for _, vendor := range []string{VendorIluvatar, VendorMooreThreads, VendorMetaX} {
		if missing := Unsupported(vendor, Features...); len(missing) != len(Features) {
			t.Errorf("%s offers workload features without acceptance evidence: missing %v", vendor, missing)
		}
	}
}
