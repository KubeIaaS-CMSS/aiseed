package api

import (
	benchmeta "aiseed.ai/aiseed/pkg/bench"
	"net/http"
)

// benchmarkMetaDTO is the benchmark dictionary and the site's queue limit:
// how long a queued run may wait before it ends unadmitted (ADR 0097).
type benchmarkMetaDTO struct {
	benchmeta.Meta
	QueueMaxWaitS int64 `json:"queue_max_wait_s"`
}

func (a *apiHandlers) getBenchmarkMeta(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, benchmarkMetaDTO{Meta: benchmeta.Dictionary(), QueueMaxWaitS: a.d.Store.BenchmarkQueuePolicy().MaxWaitSeconds})
}
