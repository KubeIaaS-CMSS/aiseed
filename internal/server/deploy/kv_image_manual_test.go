package deploy

import (
	"testing"

	"aiseed.ai/aiseed/internal/server/messages"
)

func TestImageKVChecksRecognizeTheManualEngineCommand(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		image        ImageKVOffload
		code         string
	}{
		{"unsupported tier", "exec vllm serve /m --kv-offloading-size 2", hygonVLLM021, messages.ErrorKVOffloadTierUnsupportedByImage},
		{"comment is not a tier", "exec vllm serve /m\n# --kv-offloading-size 2", hygonVLLM021, ""},
		{"helper is not a tier", "helper --kv-offloading-size 2\nexec vllm serve /m", hygonVLLM021, ""},
		{"manual needs HMA flag", "exec vllm serve /m --kv-offloading-size 2", hygonVLLM018, messages.ErrorKVOffloadNeedsHMAOff},
		{"manual HMA disabled", "exec vllm serve /m --kv-offloading-size 2 --disable-hybrid-kv-cache-manager", hygonVLLM018, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			launch := ResolvedLaunch{CommandMode: string(CommandManual), Entrypoint: []string{"/bin/sh"}, Argv: []string{"-c", tc.script}}
			err := ValidateTargetFeatures(EngineVLLM, launch, Params{Vendor: "nvidia", ImageKV: tc.image})
			if tc.code != "" {
				wantCode(t, err, tc.code)
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestManualDiskTierUsesEngineArgumentsForKernelAdmission(t *testing.T) {
	launch := ResolvedLaunch{CommandMode: string(CommandManual), Entrypoint: []string{"/bin/sh"}, Argv: []string{"-c", `exec vllm serve /m --kv-transfer-config '{"kv_connector":"OffloadingConnector","kv_connector_extra_config":{"spec_name":"TieringOffloadingSpec"}}'`}}
	if facts := ResolveRequestedFeatures(EngineVLLM, launch, Params{}); !facts.KVDiskTier {
		t.Fatal("manual native disk tier was absent from requested features")
	}
}
