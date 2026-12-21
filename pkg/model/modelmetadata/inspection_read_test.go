package modelmetadata

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"testing"
)

func TestInspectionReadFailuresRemainDistinctFromRecognition(t *testing.T) {
	for _, tc := range []struct {
		name   string
		view   FileView
		failed bool
	}{
		{"permission", diagnosticFaultView{FileView: memory(map[string]string{"config.json": `{}`}), reads: map[string]error{"config.json": fs.ErrPermission}}, true},
		{"io failure", diagnosticFaultView{FileView: memory(map[string]string{"config.json": `{}`}), reads: map[string]error{"config.json": errors.New("fixture I/O failure")}}, true},
		{"malformed json", memory(map[string]string{"config.json": `{`}), false},
		{"unknown layout", memory(map[string]string{"weights": `payload`}), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report, err := Parse(context.Background(), Input{}, tc.view)
			if err != nil {
				t.Fatal(err)
			}
			wire, err := json.Marshal(report)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(wire, &fields); err != nil {
				t.Fatal(err)
			}
			if got := string(fields["read_error"]) == "true"; got != tc.failed {
				t.Fatalf("read_error=%v want %v: %s", got, tc.failed, wire)
			}
		})
	}
}
