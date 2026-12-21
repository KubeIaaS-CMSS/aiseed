package modelmeta

import (
	"errors"
	"testing"

	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/pkg/model/modelmetadata"
)

func TestRegistrationModesAndDeletionUseTheSameEvidence(t *testing.T) {
	complete := &modelmetadata.Report{Entries: []modelmetadata.Entry{{Path: ".", Format: "gguf"}}}
	unknown := &modelmetadata.Report{}
	for _, tc := range []struct {
		name                       string
		report                     *modelmetadata.Report
		facts                      *modelmetadata.DirectoryFacts
		normal, forced             string
		deleteFiles, deleteUnknown bool
	}{
		{"complete", complete, &modelmetadata.DirectoryFacts{HasPayload: true}, "", "", true, false},
		{"unknown", unknown, &modelmetadata.DirectoryFacts{HasPayload: true}, messages.ErrorModelDirectoryRecognition, "", false, false},
		{"component", &modelmetadata.Report{Component: true}, &modelmetadata.DirectoryFacts{HasPayload: true}, messages.ErrorModelDirectoryRecognition, "", false, false},
		{"multiple", &modelmetadata.Report{Entries: []modelmetadata.Entry{{Path: "a"}, {Path: "b"}}}, &modelmetadata.DirectoryFacts{HasPayload: true}, messages.ErrorModelDirectoryRecognition, "", false, false},
		{"missing shard", &modelmetadata.Report{Entries: []modelmetadata.Entry{{Path: ".", Incomplete: true, Missing: []string{"b.safetensors"}}}}, &modelmetadata.DirectoryFacts{HasPayload: true}, messages.ErrorModelDirectoryRecognition, "", false, false},
		{"empty", complete, &modelmetadata.DirectoryFacts{}, messages.ErrorModelDirectoryEmpty, messages.ErrorModelDirectoryEmpty, false, false},
		{"unfinished", complete, &modelmetadata.DirectoryFacts{HasPayload: true, UnfinishedDownload: "weights.part"}, messages.ErrorModelDirectoryUnfinished, messages.ErrorModelDirectoryUnfinished, false, false},
		{"unreadable", &modelmetadata.Report{ReadError: true}, &modelmetadata.DirectoryFacts{HasPayload: true}, messages.ErrorModelDirectoryUnreadable, messages.ErrorModelDirectoryUnreadable, false, true},
		{"old facts", complete, nil, "", messages.ErrorAgentUpgradeRequired, false, true},
		{"old report", nil, &modelmetadata.DirectoryFacts{HasPayload: true}, messages.ErrorAgentUpgradeRequired, messages.ErrorAgentUpgradeRequired, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, force := range []bool{false, true} {
				warning, err := AdmitDirectory(tc.report, tc.facts, force)
				code := tc.normal
				if force {
					code = tc.forced
				}
				if code == "" {
					if err != nil {
						t.Fatal(err)
					}
				} else {
					var product *messages.ProductError
					if !errors.As(err, &product) || product.Code() != code {
						t.Fatalf("force=%v error=%v want %s", force, err, code)
					}
				}
				if (warning != nil) != (force && tc.normal == messages.ErrorModelDirectoryRecognition && code == "") {
					t.Fatalf("wrong warning force=%v warning=%v", force, warning)
				}
			}
			remove, err := DeleteDirectoryFiles(tc.report, tc.facts)
			if remove != tc.deleteFiles || (err != nil) != tc.deleteUnknown {
				t.Fatalf("delete remove=%v error=%v", remove, err)
			}
		})
	}
}
