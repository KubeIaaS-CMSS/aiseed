package benchexec

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"aiseed.ai/aiseed/internal/benchrun"
	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/pkg/bench/loadgen"
	"aiseed.ai/aiseed/pkg/bench/metrics"
)

// Execute drives a claimed server-origin run until it ends or ctx does.
// Statuses, warnings and process samples are written through w, bound to the
// executor's context; per-request detail goes to the artifact directory. When
// the executor stops first its writes fail and nothing records an ending: the
// next execution's first sweep does (ADR 0097 decision 6).
func (e *Executor) Execute(ctx context.Context, w store.BenchmarkExecutionWrites, run *store.BenchmarkRun) {
	client, own := e.httpClient(run)
	defer client.CloseIdleConnections()
	apiKey, _ := store.DecryptAIKey(e.d.Secretbox, run.APIKey)
	var detailMu sync.Mutex
	var detail *DetailWriter
	detailSeq := 0
	benchrun.Execute(ctx, benchrun.Run{
		ID: run.ID, Model: run.Model, Mode: run.Mode,
		Dataset: json.RawMessage(run.Dataset), Search: json.RawMessage(run.Search), TokenizerRef: run.TokenizerRef,
		// Only this server's own gateway is told the run, and only its
		// answer headers say which class a request ran at.
		Client: loadgen.Client{HTTP: client, BaseURL: run.BaseURL, APIKey: apiKey, Header: RequestHeader(run.ID, run.PriorityClass, own), ObservePriorityClass: own},
	}, benchrun.Hooks{
		Report: func(st proto.BenchmarkStatus) {
			if st.CurrentPoint != nil && !st.CurrentPoint.Warmup && len(st.Sample) > 0 {
				e.writeSample(w, run.ID, st.PointIndex, st.Sample)
			}
			_ = w.ApplyStatus(st)
		},
		Warn: func(code string) { _ = w.AddWarning(run.ID, code) },
		Result: func(seq int, r loadgen.Result) {
			detailMu.Lock()
			defer detailMu.Unlock()
			if detailSeq != seq {
				detail, _ = NewDetailWriter(e.d.ArtifactDir, run.ID, seq, run.KeepDetail, run.DetailCapMB)
				detailSeq = seq
			}
			detail.Add(r)
		},
		DetailPath: func(seq int) string {
			detailMu.Lock()
			defer detailMu.Unlock()
			if detailSeq != seq {
				return ""
			}
			path, _ := detail.Close()
			return path
		},
	})
}

// writeSample appends one process sample of point seq to the stored curve
// and, when a metrics sink is wired, to the TSDB.
func (e *Executor) writeSample(w store.BenchmarkExecutionWrites, runID uint, seq int, raw json.RawMessage) {
	var sample metrics.ProcessSample
	if json.Unmarshal(raw, &sample) != nil {
		return
	}
	now := time.Now().UTC()
	if err := w.AppendCurveSample(runID, seq, now, sample); err != nil || e.d.MetricsIngest == nil {
		// A sample the term could no longer record stays out of the TSDB
		// too, so the curve and the metrics agree.
		return
	}
	labels := map[string]string{"benchmark": fmt.Sprint(runID), "point": fmt.Sprint(seq), "node": "server"}
	ms := now.UnixMilli()
	e.d.MetricsIngest("server", []proto.MetricSample{
		{Metric: "aiseed_bench_output_tput", Labels: labels, Value: sample.OutputTput, TimeMS: ms},
		{Metric: "aiseed_bench_total_tput", Labels: labels, Value: sample.TotalTput, TimeMS: ms},
		{Metric: "aiseed_bench_request_tput", Labels: labels, Value: sample.RequestTput, TimeMS: ms},
		{Metric: "aiseed_bench_ttft_p50_ms", Labels: labels, Value: sample.TTFTP50, TimeMS: ms},
		{Metric: "aiseed_bench_tpot_p50_ms", Labels: labels, Value: sample.TPOTP50, TimeMS: ms},
		{Metric: "aiseed_bench_latency_p99_ms", Labels: labels, Value: sample.LatencyP99, TimeMS: ms},
	})
}
