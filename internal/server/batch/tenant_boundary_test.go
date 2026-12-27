package batch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBatchMissingTenantCannotActAsAdmin(t *testing.T) {
	r := newRig(t, Config{Models: platformModels}, nil)
	admin := Owner{All: true}
	owner := Owner{TenantID: 1, UserID: 1}
	f, err := r.svc.Upload(owner, "input.jsonl", strings.NewReader(inputLines(1)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.File(admin, f.ID); err == nil {
		t.Error("unscoped admin could read file")
	}
	if _, err := r.svc.Upload(admin, "bad.jsonl", strings.NewReader(inputLines(1))); err == nil {
		t.Error("accepted unscoped upload")
	}
	if rows, _, _ := r.svc.ListFiles(admin, "", "", 10); len(rows) != 0 {
		t.Error("listed files without tenant")
	}
	if d, err := r.svc.Dictionary(admin); err == nil || len(d.Models) != 0 {
		t.Error("unscoped dictionary")
	}
	h := r.svc.V1Handler(func(*http.Request) (Owner, bool) { return admin, true })
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/v1/files", nil))
	if w.Code != 401 {
		t.Errorf("unscoped caller: %d", w.Code)
	}
}

func TestBatchResumeRechecksInputTenant(t *testing.T) {
	r := newRig(t, Config{}, func(context.Context, Owner, string, []byte) Reply { return okReply("ok") })
	owner := Owner{TenantID: 1, UserID: 7}
	f, err := r.svc.Upload(owner, "in.jsonl", strings.NewReader(inputLines(1)))
	if err != nil {
		t.Fatal(err)
	}
	b, err := r.svc.CreateBatch(owner, CreateRequest{InputFileID: f.ID, Endpoint: EndpointChat, CompletionWindow: "24h"})
	if err != nil {
		t.Fatal(err)
	}
	f.TenantID = 2
	r.repo.files[f.ID] = f
	r.restart().execute(context.Background(), b, &handle{cancel: make(chan struct{})})
	got := r.repo.batches[b.ID]
	if r.send.sent() != 0 || got.Status != StatusFailed || got.ErrorCode != "input_file_unreadable" || got.OutputFileID != "" {
		t.Fatalf("sent=%d, status=%s code=%s", r.send.sent(), got.Status, got.ErrorCode)
	}
}
