// Package resourcebatch bounds synchronous resource operations. It owns no
// persistent jobs; cancellation leaves every remaining item explicitly unrun.
package resourcebatch

import (
	"aiseed.ai/aiseed/internal/server/messages"
	"context"
)

const MaxItems = 100
const (
	Succeeded   = "succeeded"
	Failed      = "failed"
	NotExecuted = "not_executed"
)

type Outcome struct {
	ID     uint
	Status string
	Err    error
}

// IDs removes duplicates in input order, retaining invalid IDs so that each
// gets its own refusal. Bounds apply to the distinct selection before any write.
func IDs(input []uint) ([]uint, error) {
	out := make([]uint, 0, len(input))
	seen := map[uint]bool{}
	for _, id := range input {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	if len(out) == 0 || len(out) > MaxItems {
		return nil, messages.NewProductError(messages.ErrorBatchSelectionInvalid, "select between 1 and 100 resources", map[string]any{"maximum": MaxItems, "selected": len(out)})
	}
	return out, nil
}

// Run dispatches serially. A completed item retains its result even when the
// request is cancelled concurrently; cancellation prevents every later dispatch.
func Run(ctx context.Context, ids []uint, apply func(uint) error) []Outcome {
	out := make([]Outcome, 0, len(ids))
	for _, id := range ids {
		item := Outcome{ID: id, Status: Succeeded}
		if err := ctx.Err(); err != nil {
			item.Status = NotExecuted
			item.Err = messages.NewProductError(messages.ErrorBatchNotExecuted, "the request was cancelled before this item was dispatched", nil)
		} else if err := apply(id); err != nil {
			item.Status = Failed
			item.Err = err
		}
		out = append(out, item)
	}
	return out
}
