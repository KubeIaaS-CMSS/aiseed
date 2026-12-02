package tsdbvm

import (
	"context"

	"aiseed.ai/aiseed/internal/server/tsdb"
)

// Combined is the tsdb.Store the vm read form injects (ADR 0085 decision 3):
// writes keep flowing to the local SQLite store — the rollback target and
// the shadow form's source of truth — while reads answer from
// VictoriaMetrics. Retain is a no-op: retention belongs to the VM
// deployment's -retentionPeriod, not to a reader.
type Combined struct {
	Write tsdb.Store // the SQLite store; never nil.
	Read  *Reader    // the VM reader; never nil.
}

// NewCombined wires the pair.
func NewCombined(write tsdb.Store, read *Reader) *Combined {
	return &Combined{Write: write, Read: read}
}

func (c *Combined) WriteBatch(samples []tsdb.Sample) error {
	return c.Write.WriteBatch(samples)
}

func (c *Combined) QueryRange(metric string, matchers map[string]string, startMS, endMS, stepMS int64) ([]tsdb.Series, error) {
	return c.Read.QueryRange(metric, matchers, startMS, endMS, stepMS)
}

func (c *Combined) QueryLatest(metric string, matchers map[string]string, sinceMS int64, asOfMS ...int64) ([]tsdb.LatestPoint, error) {
	return c.Read.QueryLatest(metric, matchers, sinceMS, asOfMS...)
}

// Retain is a no-op: see the type comment.
func (c *Combined) Retain(context.Context, int64) error { return nil }

func (c *Combined) Close() error { return nil }
