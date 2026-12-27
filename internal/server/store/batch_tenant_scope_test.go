package store

import (
	"errors"
	"testing"
	"time"
)

func TestBatchSingleRowOperationsStayInsideTenant(t *testing.T) {
	st := newTestStore(t)
	a, err := ensureDefaultTenant(st.DB())
	if err != nil {
		t.Fatal(err)
	}
	b := &Tenant{Slug: "batch-scope-b", Name: "Batch Scope B", Status: TenantStatusActive}
	if err := st.DB().Create(b).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, f := range []*BatchFile{
		{ID: "batch-scope-file-a", TenantID: a.ID, Purpose: BatchFilePurposeInput, Filename: "a.jsonl", CreatedAt: now},
		{ID: "batch-scope-file-b", TenantID: b.ID, Purpose: BatchFilePurposeInput, Filename: "b.jsonl", CreatedAt: now},
	} {
		if err := st.CreateBatchFile(f); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []*Batch{
		{ID: "batch-scope-a", TenantID: a.ID, InputFileID: "batch-scope-file-a", Endpoint: "/v1/chat/completions", CompletionWindow: "24h", Status: BatchValidating, ExpiresAt: now.Add(time.Hour)},
		{ID: "batch-scope-b", TenantID: b.ID, InputFileID: "batch-scope-file-b", Endpoint: "/v1/chat/completions", CompletionWindow: "24h", Status: BatchValidating, ExpiresAt: now.Add(time.Hour)},
	} {
		if err := st.CreateBatch(row, nil); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := st.GetBatchFileForTenant("batch-scope-file-b", a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant file read = %v", err)
	}
	if err := st.DeleteBatchFileForTenant("batch-scope-file-b", a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant file delete = %v", err)
	}
	if _, err := st.GetBatchFileForTenant("batch-scope-file-b", b.ID); err != nil {
		t.Fatalf("tenant B file disappeared: %v", err)
	}
	if _, err := st.GetBatchForTenant("batch-scope-b", a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant batch read = %v", err)
	}
	if started, err := st.StartBatchForTenant("batch-scope-b", a.ID, now); err != nil || started {
		t.Fatalf("cross-tenant start = started:%v err:%v", started, err)
	}
	if _, err := st.RequestBatchCancelForTenant("batch-scope-b", a.ID, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant cancel = %v", err)
	}
	if err := st.FinishBatchForTenant("batch-scope-b", a.ID, BatchFinish{Status: BatchCompleted, At: now}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant finish = %v", err)
	}
	row, err := st.GetBatchForTenant("batch-scope-b", b.ID)
	if err != nil || row.Status != BatchValidating {
		t.Fatalf("tenant B batch changed: row=%+v err=%v", row, err)
	}
}
