package resourcebatch

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestIDsBoundedAndStable(t *testing.T) {
	ids, err := IDs([]uint{3, 1, 3, 0, 1, 2})
	if err != nil || !reflect.DeepEqual(ids, []uint{3, 1, 0, 2}) {
		t.Fatalf("%v %v", ids, err)
	}
	tooMany := make([]uint, 101)
	for i := range tooMany {
		tooMany[i] = uint(i + 1)
	}
	if _, err := IDs(tooMany); err == nil {
		t.Fatal("unbounded batch accepted")
	}
	if _, err := IDs(nil); err == nil {
		t.Fatal("empty selection accepted")
	}
}

func TestRunStopsDispatchOnCancellationAndKeepsResults(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := []uint{}
	results := Run(ctx, []uint{3, 1, 2}, func(id uint) error {
		calls = append(calls, id)
		cancel()
		return errors.New("first failed")
	})
	if !reflect.DeepEqual(calls, []uint{3}) {
		t.Fatalf("dispatched %v", calls)
	}
	if len(results) != 3 || results[0].Status != Failed || results[1].Status != NotExecuted || results[2].Status != NotExecuted {
		t.Fatalf("%+v", results)
	}
}
