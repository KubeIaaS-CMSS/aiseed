package gpu

import (
	"context"
	"testing"
)

func TestMetaXUnknownTopologyRemainsUnknown(t *testing.T) {
	p := &MetaXProber{run: func(context.Context, ...string) (string, error) {
		return "Topology query not supported by this firmware", nil
	}}
	if got := p.Topology(t.Context()); got != "" {
		t.Fatalf("unparsed topology published: %q", got)
	}
}
