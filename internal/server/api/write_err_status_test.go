package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// No error carries a refusal to another member any more, so even a joined
// error keeps the status its handler chose.
func TestWriteErrKeepsJoinedErrorStatus(t *testing.T) {
	err := errors.Join(errors.New("commit failed"), errors.New("driver: bad connection"))
	rec := httptest.NewRecorder()
	writeErr(rec, http.StatusBadGateway, err)
	var body struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusBadGateway || body.Error != err.Error() || body.Code == "" {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

// Ordinary errors keep the status their handler chose.
func TestWriteErrKeepsOrdinaryErrorStatus(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusConflict, http.StatusBadRequest} {
		rec := httptest.NewRecorder()
		writeErr(rec, status, errors.New("disk I/O error"))
		if rec.Code != status {
			t.Fatalf("status=%d want %d", rec.Code, status)
		}
	}
}
