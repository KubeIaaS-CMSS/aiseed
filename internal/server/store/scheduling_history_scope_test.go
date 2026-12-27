package store

import (
	"errors"
	"testing"
)

func TestSchedulingHistoryRequiresTenant(t *testing.T) {
	s := newTestStore(t)
	if rows, err := s.SchedulingHistory(SchedulingHistoryFilter{}); !errors.Is(err, ErrTenantContextRequired) || len(rows) != 0 {
		t.Errorf("missing scope: rows=%d err=%v", len(rows), err)
	}
}
