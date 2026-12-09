package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"aiseed.ai/aiseed/internal/server/api/dto"
)

// LogsStorageService is the log storage setting (ADR 0086): VictoriaLogs is
// the only log store, so the setting is the endpoint and its auth headers.
// The app implements it over the store and internal/server/logsvl.
type LogsStorageService interface {
	// Forward is the setting, header values withheld, with the store's
	// write-side status.
	Forward() dto.LogsStorage
	// UpdateForward validates and stores the whole setting and applies it
	// at once; a refused one is a *LogsStorageError.
	UpdateForward(ctx context.Context, update dto.LogsStorageUpdate) (dto.LogsStorage, error)
	// TestForward sends one test line with a draft setting; a draft that
	// is not valid is a *LogsStorageError, a VL that refuses is a
	// result.
	TestForward(ctx context.Context, update dto.LogsStorageUpdate) (dto.LogsStorageTest, error)
}

// ErrLogsStorageUnavailable answers the logs-storage routes of a server
// built without the service (a harness).
var ErrLogsStorageUnavailable = errors.New("logs storage is not available")

// LogsStorageError is a refused logs-storage setting, carried to the
// client as a product error.
type LogsStorageError struct {
	Code     string
	Fallback string
	Params   map[string]any
}

func (e *LogsStorageError) Error() string { return e.Fallback }

// getLogsStorage serves GET /api/v1/logs-storage. Any signed-in user may
// read it: no secret is in it.
func (a *apiHandlers) getLogsStorage(w http.ResponseWriter, r *http.Request) {
	if a.d.LogsStorage == nil {
		writeErr(w, http.StatusNotFound, ErrLogsStorageUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, a.d.LogsStorage.Forward())
}

// putLogsStorage serves PUT /api/v1/logs-storage (administrators).
func (a *apiHandlers) putLogsStorage(w http.ResponseWriter, r *http.Request) {
	update, ok := a.logsStorageUpdateBody(w, r)
	if !ok {
		return
	}
	out, err := a.d.LogsStorage.UpdateForward(r.Context(), update)
	if err != nil {
		writeLogsStorageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// testLogsStorage serves POST /api/v1/logs-storage/test
// (administrators): one line to the draft setting's VictoriaLogs. The
// answer is 200 either way; ok says whether VL took it.
func (a *apiHandlers) testLogsStorage(w http.ResponseWriter, r *http.Request) {
	update, ok := a.logsStorageUpdateBody(w, r)
	if !ok {
		return
	}
	out, err := a.d.LogsStorage.TestForward(r.Context(), update)
	if err != nil {
		writeLogsStorageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *apiHandlers) logsStorageUpdateBody(w http.ResponseWriter, r *http.Request) (dto.LogsStorageUpdate, bool) {
	var update dto.LogsStorageUpdate
	if a.d.LogsStorage == nil {
		writeErr(w, http.StatusNotFound, ErrLogsStorageUnavailable)
		return update, false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&update); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return update, false
	}
	return update, true
}

func writeLogsStorageError(w http.ResponseWriter, err error) {
	var se *LogsStorageError
	if errors.As(err, &se) {
		writeProductError(w, http.StatusBadRequest, se.Code, se.Fallback, se.Params)
		return
	}
	writeErr(w, http.StatusInternalServerError, err)
}
