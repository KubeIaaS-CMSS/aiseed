package api

import (
	"encoding/json"
	"fmt"
	"time"

	"aiseed.ai/aiseed/internal/benchrun"
	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/api/dto"

	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/pkg/bench/dataset"
)

// benchmarkDTO is deliberately separate from the GORM entity.
type benchmarkDTO struct {
	ID           uint   `json:"id"`
	Name         string `json:"name"`
	TargetKind   string `json:"target_kind"`
	DeploymentID uint   `json:"deployment_id,omitempty"`
	InstanceUUID string `json:"instance_uuid,omitempty"`
	BaseURL      string `json:"base_url,omitempty"`
	Model        string `json:"model"`
	LoadOrigin   string `json:"load_origin"`
	// PriorityClass is the request priority class the run asked the gateway
	// for (the configuration); each request's detail says the class it ran
	// at. Absent when it asked for none.
	PriorityClass     string          `json:"priority_class,omitempty"`
	NumGPUs           int             `json:"num_gpus"`
	Dataset           json.RawMessage `json:"dataset,omitempty"`
	Mode              string          `json:"mode"`
	Search            json.RawMessage `json:"search,omitempty"`
	TokenizerRef      string          `json:"tokenizer_ref,omitempty"`
	TargetSnapshot    json.RawMessage `json:"target_snapshot,omitempty"`
	Warnings          []string        `json:"warnings,omitempty"`
	DeploymentDeleted bool            `json:"deployment_deleted,omitempty"`
	InstanceDeleted   bool            `json:"instance_deleted,omitempty"`
	KeepDetail        bool            `json:"keep_detail"`
	DetailCapMB       int             `json:"detail_cap_mb"`
	State             string          `json:"state"`
	Progress          json.RawMessage `json:"progress,omitempty"`
	Verdict           json.RawMessage `json:"verdict,omitempty"`
	Error             string          `json:"error,omitempty"`
	// Failure is the code, params and English fallback of why the run
	// failed, or of why the queue ended it unadmitted, which the console
	// renders from the code; nil when the run did not end with a code (Error
	// then stays the only description).
	Failure   *dto.ProductMessage       `json:"failure,omitempty"`
	BestPoint *benchmarkPointSummaryDTO `json:"best_point,omitempty"`
	Points    []benchmarkPointDTO       `json:"points,omitempty"`
	CreatedAt time.Time                 `json:"created_at"`
	// Queue is where a queued run stands now; absent once it is admitted or
	// ended.
	Queue *benchmarkQueueDTO `json:"queue,omitempty"`
	// AdmittedAt is when the server admitted the run (its clock); absent for
	// a run not admitted yet and for runs from before admission was recorded.
	AdmittedAt *time.Time `json:"admitted_at,omitempty"`
	// QueueWaitMS is admitted_at - created_at, observed; null when it is not
	// known, which is not 0 (ADR 0097 decision 4).
	QueueWaitMS *int64     `json:"queue_wait_ms"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	EndedAt     *time.Time `json:"ended_at,omitempty"`
	// CanCancel and CanDelete say which of the two the run allows now.
	CanCancel bool `json:"can_cancel"`
	CanDelete bool `json:"can_delete"`
	// Ended says the run has finished (done, failed or canceled) and will
	// not change again, so its points and verdict are final; derived from
	// State, not stored.
	Ended bool `json:"ended"`
}

// benchmarkQueueDTO is a queued run's place: Position is 1 when it is next
// among the runs it contends with; Blockers name, per way it overlaps, the
// oldest run holding it back; ExpiresAt is when it ends unadmitted.
type benchmarkQueueDTO struct {
	Position  int                   `json:"position"`
	Blockers  []benchmarkBlockerDTO `json:"blockers"`
	ExpiresAt time.Time             `json:"expires_at"`
}

type benchmarkBlockerDTO struct {
	RunID   uint   `json:"run_id"`
	RunName string `json:"run_name"`
	Kind    string `json:"kind"`
}

type benchmarkModelsDTO struct {
	Models        []string `json:"models"`
	NormalizedURL string   `json:"normalized_url"`
	Notice        string   `json:"notice,omitempty"`
}

type benchmarkPointDTO struct {
	ID            uint                   `json:"id"`
	Seq           int                    `json:"seq"`
	Concurrency   int                    `json:"concurrency"`
	TargetISL     int                    `json:"target_isl"`
	TargetOSL     int                    `json:"target_osl"`
	RequestRate   float64                `json:"request_rate"`
	State         string                 `json:"state"`
	ActualISL     float64                `json:"actual_isl"`
	ActualOSL     float64                `json:"actual_osl"`
	InputTokens   int64                  `json:"input_tokens"`
	OutputTokens  int64                  `json:"output_tokens"`
	Success       int                    `json:"success"`
	Errors        int                    `json:"errors"`
	OutputTput    float64                `json:"output_tput"`
	TotalTput     float64                `json:"total_tput"`
	MaxOutputTput float64                `json:"max_output_tput"`
	MaxTotalTput  float64                `json:"max_total_tput"`
	RequestTput   float64                `json:"request_tput"`
	AvgTTFT       float64                `json:"avg_ttft"`
	P50TTFT       float64                `json:"p50_ttft"`
	P99TTFT       float64                `json:"p99_ttft"`
	AvgTPOT       float64                `json:"avg_tpot"`
	P50TPOT       float64                `json:"p50_tpot"`
	P99TPOT       float64                `json:"p99_tpot"`
	AvgLatency    float64                `json:"avg_latency"`
	P50Latency    float64                `json:"p50_latency"`
	P99Latency    float64                `json:"p99_latency"`
	LongTail      *dto.BenchmarkLongTail `json:"long_tail,omitempty"`
	DetailPath    string                 `json:"detail_path,omitempty"`
	StartedAt     *time.Time             `json:"started_at,omitempty"`
	EndedAt       *time.Time             `json:"ended_at,omitempty"`
}

// benchmarkPointSummaryDTO keeps list responses small while exposing the
// persisted verdict point needed to render an evidence-backed summary.
type benchmarkPointSummaryDTO struct {
	Seq         int     `json:"seq"`
	Concurrency int     `json:"concurrency"`
	TargetISL   int     `json:"target_isl"`
	TargetOSL   int     `json:"target_osl"`
	RequestRate float64 `json:"request_rate"`
	OutputTput  float64 `json:"output_tput"`
	RequestTput float64 `json:"request_tput"`
	P99TTFT     float64 `json:"p99_ttft"`
}

func benchmarkPointDTOFromEntity(p store.BenchmarkPoint) benchmarkPointDTO {
	out := benchmarkPointDTO{ID: p.ID, Seq: p.Seq, Concurrency: p.Concurrency, TargetISL: p.TargetISL, TargetOSL: p.TargetOSL, RequestRate: p.RequestRate, State: p.State, ActualISL: p.ActualISL, ActualOSL: p.ActualOSL, InputTokens: p.InputTokens, OutputTokens: p.OutputTokens, Success: p.Success, Errors: p.Errors, OutputTput: p.OutputTput, TotalTput: p.TotalTput, MaxOutputTput: p.MaxOutputTput, MaxTotalTput: p.MaxTotalTput, RequestTput: p.RequestTput, AvgTTFT: p.AvgTTFT, P50TTFT: p.P50TTFT, P99TTFT: p.P99TTFT, AvgTPOT: p.AvgTPOT, P50TPOT: p.P50TPOT, P99TPOT: p.P99TPOT, AvgLatency: p.AvgLatency, P50Latency: p.P50Latency, P99Latency: p.P99Latency, LongTail: benchmarkLongTailDTO(p.LongTail), DetailPath: p.DetailPath, StartedAt: utcTimePtr(p.StartedAt), EndedAt: utcTimePtr(p.EndedAt)}
	if out.LongTail != nil && out.LongTail.Evidence != nil && out.LongTail.Evidence.Version == 1 {
		all := out.LongTail.Evidence.All
		out.AvgTTFT, out.P50TTFT, out.P99TTFT = all.TTFT.MeanMs, all.TTFT.P50Ms, all.TTFT.P99Ms
		out.AvgTPOT, out.P50TPOT, out.P99TPOT = all.TPOT.MeanMs, all.TPOT.P50Ms, all.TPOT.P99Ms
		out.AvgLatency, out.P50Latency, out.P99Latency = all.LastOutputLatency.MeanMs, all.LastOutputLatency.P50Ms, all.LastOutputLatency.P99Ms
	}
	return out
}

// benchmarkDTOs renders runs. When any of them is queued it reads the queue
// once, from the open runs, for all of them.
func (a *apiHandlers) benchmarkDTOs(runs []store.BenchmarkRun, points bool) ([]benchmarkDTO, error) {
	var queue store.BenchmarkQueueView
	visibleRuns := make(map[uint]struct{}, len(runs))
	for _, run := range runs {
		visibleRuns[run.ID] = struct{}{}
	}
	for i := range runs {
		if runs[i].State == "queued" {
			view, err := a.d.Store.BenchmarkQueueView()
			if err != nil {
				return nil, err
			}
			queue = view
			break
		}
	}
	out := make([]benchmarkDTO, 0, len(runs))
	for i := range runs {
		out = append(out, a.benchmarkDTO(&runs[i], points, queue, visibleRuns))
	}
	return out, nil
}

// oneBenchmarkDTO renders one run.
func (a *apiHandlers) oneBenchmarkDTO(rn *store.BenchmarkRun, points bool) (benchmarkDTO, error) {
	runs, err := a.d.Store.ListBenchmarkRunsForTenant(rn.TenantID)
	if err != nil || len(runs) == 0 {
		runs = []store.BenchmarkRun{*rn}
	}
	out, err := a.benchmarkDTOs(runs, points)
	if err != nil {
		return benchmarkDTO{}, err
	}
	for i := range out {
		if out[i].ID == rn.ID {
			return out[i], nil
		}
	}
	return benchmarkDTO{}, store.ErrNotFound
}

func (a *apiHandlers) benchmarkDTO(rn *store.BenchmarkRun, points bool, queue store.BenchmarkQueueView, visible ...map[uint]struct{}) benchmarkDTO {
	visibleRuns := map[uint]struct{}{rn.ID: {}}
	if len(visible) > 0 && visible[0] != nil {
		visibleRuns = visible[0]
	}
	d := benchmarkDTO{ID: rn.ID, Name: rn.Name, TargetKind: rn.TargetKind, DeploymentID: rn.DeploymentID, InstanceUUID: rn.InstanceUUID, BaseURL: rn.BaseURL, Model: rn.Model, LoadOrigin: rn.LoadOrigin, PriorityClass: rn.PriorityClass, NumGPUs: rn.NumGPUs, Dataset: json.RawMessage(rn.Dataset), Mode: rn.Mode, Search: json.RawMessage(rn.Search), TokenizerRef: rn.TokenizerRef, TargetSnapshot: json.RawMessage(rn.TargetSnapshot), KeepDetail: rn.KeepDetail, DetailCapMB: rn.DetailCapMB, State: rn.State, Progress: json.RawMessage(rn.Progress), Verdict: json.RawMessage(rn.Verdict), Error: rn.Error, CreatedAt: utcTime(rn.CreatedAt), AdmittedAt: utcTimePtr(rn.AdmittedAt), StartedAt: utcTimePtr(rn.StartedAt), EndedAt: utcTimePtr(rn.EndedAt)}
	open := store.BenchmarkRunOpen(rn.State)
	d.CanCancel, d.CanDelete, d.Ended = open, !open, !open
	if rn.AdmittedAt != nil {
		wait := rn.AdmittedAt.Sub(rn.CreatedAt).Milliseconds()
		d.QueueWaitMS = &wait
	}
	if standing, ok := queue.Standing(rn.ID); ok && rn.State == "queued" {
		d.Queue = &benchmarkQueueDTO{Position: standing.Position, Blockers: make([]benchmarkBlockerDTO, 0, len(standing.Blockers)), ExpiresAt: utcTime(rn.CreatedAt.Add(queue.MaxWait))}
		for _, b := range standing.Blockers {
			if _, visible := visibleRuns[b.RunID]; !visible {
				continue
			}
			d.Queue.Blockers = append(d.Queue.Blockers, benchmarkBlockerDTO{RunID: b.RunID, RunName: b.RunName, Kind: b.Kind})
		}
	}
	if rn.Warnings != "" {
		_ = json.Unmarshal([]byte(rn.Warnings), &d.Warnings)
	}
	if rn.TargetKind == "instance" {
		if _, err := a.d.Store.GetDeploymentForTenant(rn.DeploymentID, rn.TenantID); err == store.ErrNotFound {
			d.DeploymentDeleted = true
		}
		if rn.InstanceUUID != "" {
			_, instanceErr := a.d.Store.InstanceByUUIDForTenant(rn.InstanceUUID, rn.TenantID)
			if instanceErr == store.ErrNotFound {
				d.InstanceDeleted = true
			}
		}
	}
	d.Failure = benchmarkFailure(rn)
	var verdict store.BenchmarkVerdict
	if json.Unmarshal([]byte(rn.Verdict), &verdict) == nil && verdict.BestPointSeq > 0 {
		if entity, err := a.d.Store.GetBenchmarkPointForTenant(rn.ID, verdict.BestPointSeq, rn.TenantID); err == nil {
			point := benchmarkPointSummaryDTO{Seq: entity.Seq, Concurrency: entity.Concurrency, TargetISL: entity.TargetISL, TargetOSL: entity.TargetOSL, RequestRate: entity.RequestRate, OutputTput: entity.OutputTput, RequestTput: entity.RequestTput, P99TTFT: entity.P99TTFT}
			d.BestPoint = &point
		}
	}
	if points {
		entities, _ := a.d.Store.ListBenchmarkPointsForTenant(rn.ID, rn.TenantID)
		d.Points = make([]benchmarkPointDTO, 0, len(entities))
		for _, p := range entities {
			if p.State == "running" {
				continue
			}
			d.Points = append(d.Points, benchmarkPointDTOFromEntity(p))
		}
		d.Warnings = currentBenchmarkWarnings(d.Warnings, rn.Dataset, entities)
	}
	return d
}

// benchmarkFailure reads a failed run's code from what is already stored: the
// server-restart code the store writes into Error, or the code the last
// status report carried (Progress is the persisted proto.BenchmarkStatus).
func benchmarkFailure(rn *store.BenchmarkRun) *dto.ProductMessage {
	if rn.State != "failed" && (rn.State != "canceled" || rn.Error != store.BenchmarkErrorQueueExpired) {
		return nil
	}
	if rn.Error == store.BenchmarkErrorServerRestarted {
		return &dto.ProductMessage{Code: store.BenchmarkErrorServerRestarted, Message: "The server restarted and interrupted the evaluation; completed points were retained."}
	}
	var progress proto.BenchmarkStatus
	if json.Unmarshal([]byte(rn.Progress), &progress) != nil || progress.Code == "" {
		return nil
	}
	params := progress.Params
	switch progress.Code {
	case messages.ErrorBenchmarkCredentialExpired:
		if progress.QueueCredentialReason != "" {
			params = map[string]any{"reason": progress.QueueCredentialReason}
		}
	case messages.ErrorBenchmarkQueueExpired:
		if rn.EndedAt != nil {
			params = map[string]any{"waited_s": int64(rn.EndedAt.Sub(rn.CreatedAt) / time.Second)}
		}
	case messages.ErrorBenchmarkTargetGone:
		var id string
		switch progress.QueueMissingTarget {
		case proto.BenchmarkQueueTargetDeployment:
			id = fmt.Sprint(rn.DeploymentID)
		case proto.BenchmarkQueueTargetInstance:
			id = rn.InstanceUUID
		case proto.BenchmarkQueueTargetNode:
			id = rn.LoadOrigin
		}
		if id != "" {
			params = map[string]any{"what": string(progress.QueueMissingTarget), "id": id}
		}
	}
	message := rn.Error
	switch progress.Code {
	case messages.ErrorBenchmarkCredentialExpired:
		message = credentialRefusalFallback(params["reason"])
	case messages.ErrorBenchmarkQueueExpired:
		message = "The evaluation reached the queue wait limit and was canceled."
		if waited, ok := params["waited_s"]; ok {
			message = fmt.Sprintf("The evaluation waited %v s without admission and was canceled at the queue wait limit.", waited)
		}
	case messages.ErrorBenchmarkTargetGone:
		message = "The evaluation target was deleted while it was queued."
		if what, ok := params["what"]; ok {
			message = fmt.Sprintf("The evaluation's %v %v was deleted while it was queued.", what, params["id"])
		}
	}
	return &dto.ProductMessage{Code: proto.NormalizeCode(progress.Code), Params: params, Message: message}
}

func currentBenchmarkWarnings(warnings []string, rawDataset string, points []store.BenchmarkPoint) []string {
	const agenticDrift = "BENCHMARK_AGENTIC_LENGTH_DRIFT"
	var config dataset.Config
	if json.Unmarshal([]byte(rawDataset), &config) != nil || config.Kind != "agentic" {
		return warnings
	}
	observed, exceeded := false, false
	for _, point := range points {
		if point.State == "running" || point.ActualISL <= 0 {
			continue
		}
		observed = true
		exceeded = exceeded || dataset.AgenticLengthDriftExceeded(point.ActualISL, config.MeanInputTokens)
	}
	if !observed || exceeded {
		return warnings
	}
	out := make([]string, 0, len(warnings))
	for _, warning := range warnings {
		if warning != agenticDrift {
			out = append(out, warning)
		}
	}
	return out
}

// benchmarkLongTailDTO reads a point's stored long_tail document
// (benchrun.LongTailDoc); nil when there is none or it does not parse.
func benchmarkLongTailDTO(raw string) *dto.BenchmarkLongTail {
	if raw == "" {
		return nil
	}
	var doc benchrun.LongTailDoc
	if json.Unmarshal([]byte(raw), &doc) != nil {
		return nil
	}
	out := &dto.BenchmarkLongTail{
		TTFTMS: doc.TTFT, TPOTMS: doc.TPOT, LatencyMS: doc.Latency, ITLMS: doc.ITL,
		ApproximateTokens: doc.ApproximateTokens, KVHitRate: doc.KVHitRate, CacheReportCoverage: doc.CacheReportCoverage,
		PeakInputTokens: doc.PeakInputTokens,
		Evidence:        doc.Evidence,
	}
	if doc.Speculative != nil {
		out.Speculative = &dto.BenchmarkSpeculative{TokensPerIteration: doc.Speculative.TokensPerIteration, AcceptanceRate: doc.Speculative.AcceptanceRate}
	}
	return out
}
