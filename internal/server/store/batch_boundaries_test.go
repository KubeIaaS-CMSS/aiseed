package store

import (
	"errors"
	"testing"
	"time"
)

func TestBatchScopeRequiredForWritesAndCursors(t *testing.T) {
	s := newTestStore(t)
	a := testTenantID(t, s)
	b := &Tenant{Slug: "scope-other", Name: "Scope Other", Status: TenantStatusActive}
	if err := s.DB().Create(b).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := s.CreateBatchFile(&BatchFile{ID: "missing"}); !errors.Is(err, ErrTenantContextRequired) {
		t.Errorf("unscoped file: %v", err)
	}
	if err := s.CreateBatch(&Batch{ID: "missing", Status: BatchValidating}, nil); !errors.Is(err, ErrTenantContextRequired) {
		t.Errorf("unscoped job: %v", err)
	}
	for i, tenant := range []uint{b.ID, a} {
		id := []string{"foreign", "own"}[i]
		at := now.Add(time.Duration(i) * time.Minute)
		if err := s.CreateBatchFile(&BatchFile{ID: id, TenantID: tenant, Purpose: BatchFilePurposeInput, CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
		if err := s.CreateBatch(&Batch{ID: id, TenantID: tenant, InputFileID: id, Status: BatchValidating, CreatedAt: at}, nil); err != nil {
			t.Fatal(err)
		}
	}
	filter := BatchOwnerFilter{TenantID: a}
	if fs, err := s.ListBatchFiles(filter, "", "foreign", 10); err != nil || len(fs) != 1 || fs[0].ID != "own" {
		t.Errorf("foreign file cursor: %v %v", fs, err)
	}
	if bs, err := s.ListBatchesAfter(filter, "foreign", 10); err != nil || len(bs) != 1 || bs[0].ID != "own" {
		t.Errorf("foreign job cursor: %v %v", bs, err)
	}
	if _, n, err := s.ListBatchesPage(BatchOwnerFilter{}, nil, 0, 10); n != 0 {
		t.Errorf("unscoped count=%d error=%v", n, err)
	}
	if err := s.CreateBatch(&Batch{ID: "bad", TenantID: a, InputFileID: "foreign", Status: BatchValidating}, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("foreign input accepted: %v", err)
	}
	if err := s.FinishBatchForTenant("own", a, BatchFinish{Status: BatchCompleted, At: now, Output: &BatchFile{ID: "out", TenantID: b.ID, Purpose: BatchFilePurposeOutput}}); !errors.Is(err, ErrNotFound) {
		t.Errorf("foreign output accepted: %v", err)
	}
	if row, err := s.GetBatchForTenant("own", a); err != nil || row.Status != BatchValidating {
		t.Errorf("failed finish changed batch: %+v %v", row, err)
	}
}
