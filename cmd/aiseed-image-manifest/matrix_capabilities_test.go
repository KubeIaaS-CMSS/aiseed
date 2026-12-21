package main

import (
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/server/imagecatalog/manifest"
)

func TestMatrixCapabilitiesAreExplicitAndStrict(t *testing.T) {
	base := `items:
  - id: cuda13.0-vllm0.34.0
    revision: r1
    backend: cuda
    builder: prebuilt
    artifact: quay.io/aiseed/aiseed-runner@sha256:7101f82edb338dbb5657d8368b3e9e6b2fc517c2bd5ec278c62531c97bb94c5f
    platforms: [linux/amd64]
`
	for _, tc := range []struct {
		name, declaration string
		valid             bool
	}{
		{"declared false", "    capabilities:\n      dgpu: false\n", true},
		{"top level KV", "    kv_offload:\n      memory_tier: unsupported\n", false},
		{"top level dGPU", "    dgpu: false\n", false},
		{"unknown capability", "    capabilities:\n      unknown: true\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := generate([]byte(base+tc.declaration), options{Date: "2026-12-12"})
			if !tc.valid {
				if err == nil || !strings.Contains(err.Error(), "field") {
					t.Fatalf("invalid declaration accepted: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			catalog, err := manifest.Parse(body)
			if err != nil {
				t.Fatal(err)
			}
			value := catalog.Series[0].Versions[0].Capabilities.DGPU
			if value == nil || *value {
				t.Fatal("explicit false declaration was lost")
			}
		})
	}
}
