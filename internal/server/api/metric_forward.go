package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"aiseed.ai/aiseed/internal/server/api/dto"
)

// MetricsForwardService is the metrics-storage configuration service
// (ADR 0085): its stored setting (VictoriaMetrics endpoint and headers)
// and the running write path. The app implements it over the store and
// internal/server/tsdbvm.
type MetricsForwardService interface {
	// Forward is the setting, header values withheld, with the
	// forwarding's status.
	Forward() dto.MetricsForward
	// UpdateForward validates and stores the whole setting and applies it
	// at once; a refused one is a *MetricsForwardError.
	UpdateForward(ctx context.Context, update dto.MetricsForwardUpdate) (dto.MetricsForward, error)
	// TestForward sends one test line with a draft setting; a draft that
	// is not valid is a *MetricsForwardError, a VM that refuses is a
	// result.
	TestForward(ctx context.Context, update dto.MetricsForwardUpdate) (dto.MetricsForwardTest, error)
}

// ErrMetricsForwardUnavailable answers the metrics-forward routes of a
// server built without the service (a harness).
var ErrMetricsForwardUnavailable = errors.New("metrics forwarding is not available")

// MetricsForwardError is a refused metrics-forward setting, carried to the
// client as a product error.
type MetricsForwardError struct {
	Code     string
	Fallback string
	Params   map[string]any
}

func (e *MetricsForwardError) Error() string { return e.Fallback }

// getMetricsForward serves GET /api/v1/metrics-forward. Any signed-in user
// may read it: no secret is in it.
func (a *apiHandlers) getMetricsForward(w http.ResponseWriter, r *http.Request) {
	if a.d.MetricsForward == nil {
		writeErr(w, http.StatusNotFound, ErrMetricsForwardUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, a.d.MetricsForward.Forward())
}

// putMetricsForward serves PUT /api/v1/metrics-forward (administrators).
func (a *apiHandlers) putMetricsForward(w http.ResponseWriter, r *http.Request) {
	update, ok := a.metricsForwardUpdateBody(w, r)
	if !ok {
		return
	}
	out, err := a.d.MetricsForward.UpdateForward(r.Context(), update)
	if err != nil {
		writeMetricsForwardError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// testMetricsForward serves POST /api/v1/metrics-forward/test
// (administrators): one line to the draft setting's VM. The answer is 200
// either way; ok says whether VM took it.
func (a *apiHandlers) testMetricsForward(w http.ResponseWriter, r *http.Request) {
	update, ok := a.metricsForwardUpdateBody(w, r)
	if !ok {
		return
	}
	out, err := a.d.MetricsForward.TestForward(r.Context(), update)
	if err != nil {
		writeMetricsForwardError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *apiHandlers) metricsForwardUpdateBody(w http.ResponseWriter, r *http.Request) (dto.MetricsForwardUpdate, bool) {
	var update dto.MetricsForwardUpdate
	if a.d.MetricsForward == nil {
		writeErr(w, http.StatusNotFound, ErrMetricsForwardUnavailable)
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

func writeMetricsForwardError(w http.ResponseWriter, err error) {
	var fe *MetricsForwardError
	if errors.As(err, &fe) {
		writeProductError(w, http.StatusBadRequest, fe.Code, fe.Fallback, fe.Params)
		return
	}
	writeErr(w, http.StatusInternalServerError, err)
}
