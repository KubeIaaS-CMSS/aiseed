package store

import (
	"errors"
	"testing"
)

func TestModelOperationsReadsCurrentDeclarationAndPreservesErrors(t *testing.T) {
	s := newTestStore(t)
	model, err := s.UpsertModel(&Model{Source: "huggingface", SourceID: "fixture/model", Name: "fixture", Operations: `[{"type":"openai.chat"}]`})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := s.ModelOperations(model.ID)
	if err != nil || raw != model.Operations {
		t.Fatalf("operations=%q err=%v", raw, err)
	}
	changed := `[{"type":"openai.rerank"}]`
	if err := s.db.Model(&Model{}).Where("id = ?", model.ID).Update("operations", changed).Error; err != nil {
		t.Fatal(err)
	}
	if raw, err := s.ModelOperations(model.ID); err != nil || raw != changed {
		t.Fatalf("updated=%q err=%v", raw, err)
	}
	if _, err := s.ModelOperations(model.ID + 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing=%v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ModelOperations(model.ID); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("closed store=%v", err)
	}
}
