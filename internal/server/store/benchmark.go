package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/messages"
)

const BenchmarkErrorServerRestarted = "BENCHMARK_SERVER_RESTARTED"

// BenchmarkErrorDatasetLoadFailed is dataset.LoadErrorCode as the run's
// failure code (proto.BenchmarkStatus.Code); declared here with the other run
// failure codes the console translates, and held equal to its producer's
// constant by TestBenchmarkErrorCodesMatchTheirProducers.
const BenchmarkErrorDatasetLoadFailed = "BENCHMARK_DATASET_LOAD_FAILED"

// Failure codes the queue writes on a run it ends (ADR 0097). Both are
// stored in the run's typed progress document. Parameters are derived from
// existing run timestamps and target identifiers by the read model.
const (
	// BenchmarkErrorQueueExpired ends a queued run that waited longer than
	// the site allows; params {waited_s}.
	BenchmarkErrorCredentialExpired = messages.ErrorBenchmarkCredentialExpired
	BenchmarkErrorQueueExpired      = messages.ErrorBenchmarkQueueExpired
	// BenchmarkErrorTargetGone fails a queued run whose target was deleted
	// while it waited; params {what, id}, what one of deployment, instance
	// or node.
	BenchmarkErrorTargetGone = messages.ErrorBenchmarkTargetGone
)

var ErrBenchmarkActive = errors.New("benchmark is active; cancel it before deleting")

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

func (s *Store) GetBenchmarkRun(id uint) (*BenchmarkRun, error) {
	var r BenchmarkRun
	err := s.db.First(&r, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &r, err
}

func (s *Store) GetBenchmarkRunForTenant(id, tenantID uint) (*BenchmarkRun, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var r BenchmarkRun
	err := s.db.Where("id = ? AND tenant_id = ?", id, tenantID).First(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &r, err
}

func (s *Store) ListBenchmarkRuns() ([]BenchmarkRun, error) {
	var out []BenchmarkRun
	return out, s.db.Order("id desc").Find(&out).Error
}

func (s *Store) ListBenchmarkRunsForTenant(tenantID uint) ([]BenchmarkRun, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var out []BenchmarkRun
	return out, s.db.Where("tenant_id = ?", tenantID).Order("id desc").Find(&out).Error
}

// CountActiveBenchmarkRuns counts the runs admitted and not yet finished;
// queued runs are counted apart (CountQueuedBenchmarkRuns).
func (s *Store) CountActiveBenchmarkRuns() (int64, error) {
	var n int64
	return n, s.db.Model(&BenchmarkRun{}).Where("state IN ?", activeBenchmarkStates).Count(&n).Error
}

func (s *Store) ListBenchmarkPoints(runID uint) ([]BenchmarkPoint, error) {
	var out []BenchmarkPoint
	return out, s.db.Where("run_id = ?", runID).Order("seq asc").Find(&out).Error
}

func (s *Store) ListBenchmarkPointsForTenant(runID, tenantID uint) ([]BenchmarkPoint, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var out []BenchmarkPoint
	err := s.db.Where("run_id = ? AND run_id IN (SELECT id FROM benchmark_runs WHERE tenant_id = ?)", runID, tenantID).Order("seq asc").Find(&out).Error
	return out, err
}

func (s *Store) GetBenchmarkPoint(runID uint, seq int) (*BenchmarkPoint, error) {
	var point BenchmarkPoint
	err := s.db.Where("run_id = ? AND seq = ?", runID, seq).First(&point).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &point, err
}

func (s *Store) GetBenchmarkPointForTenant(runID uint, seq int, tenantID uint) (*BenchmarkPoint, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var point BenchmarkPoint
	err := s.db.Where("run_id = ? AND seq = ? AND run_id IN (SELECT id FROM benchmark_runs WHERE tenant_id = ?)", runID, seq, tenantID).First(&point).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &point, err
}

func (s *Store) UpsertBenchmarkPoint(p *BenchmarkPoint) error {
	var existing BenchmarkPoint
	err := s.db.Where("run_id = ? AND seq = ?", p.RunID, p.Seq).First(&existing).Error
	if err == gorm.ErrRecordNotFound {
		return s.db.Create(p).Error
	}
	if err != nil {
		return err
	}
	if p.Curve == "" {
		p.Curve = existing.Curve
	}
	p.ID = existing.ID
	p.CreatedAt = existing.CreatedAt
	return s.db.Save(p).Error
}

// UpsertBenchmarkPointForTenant writes a point only when its parent run is
// owned by tenantID. The point deliberately does not duplicate TenantID; the
// run is its ownership boundary.
func (s *Store) UpsertBenchmarkPointForTenant(p *BenchmarkPoint, tenantID uint) error {
	if tenantID == 0 {
		return ErrTenantContextRequired
	}
	if _, err := s.GetBenchmarkRunForTenant(p.RunID, tenantID); err != nil {
		return err
	}
	return s.UpsertBenchmarkPoint(p)
}

func (s *Store) SetBenchmarkPointDetail(runID uint, seq int, path string) error {
	return s.db.Model(&BenchmarkPoint{}).Where("run_id = ? AND seq = ?", runID, seq).Update("detail_path", path).Error
}

// SetBenchmarkPointDetailForTenant keeps retained detail inside the run's
// tenant scope. Detail paths are derived from the run and must not be changed
// through an unrelated tenant's request or callback.
func (s *Store) SetBenchmarkPointDetailForTenant(runID uint, seq int, path string, tenantID uint) error {
	if tenantID == 0 {
		return ErrTenantContextRequired
	}
	result := s.db.Model(&BenchmarkPoint{}).
		Where("run_id = ? AND seq = ? AND run_id IN (SELECT id FROM benchmark_runs WHERE tenant_id = ?)", runID, seq, tenantID).
		Update("detail_path", path)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) CancelBenchmarkRun(id uint, reason string) error {
	_, err := s.CancelBenchmarkRunAndCheckExecution(id, reason)
	return err
}

// CancelBenchmarkRunForTenant is the request-path form of cancellation. A
// caller must identify the active tenant; a zero tenant is never treated as a
// wildcard here.
func (s *Store) CancelBenchmarkRunForTenant(id, tenantID uint, reason string) (bool, error) {
	if tenantID == 0 {
		return false, ErrTenantContextRequired
	}
	run, err := s.GetBenchmarkRunForTenant(id, tenantID)
	if err != nil {
		return false, err
	}
	return s.cancelBenchmarkRun(run, reason, tenantID)
}

// CancelBenchmarkRunAndCheckExecution commits cancellation and says whether an
// execution may need stopping. Only an atomic queued-to-canceled update proves
// no executor could claim the run; an earlier read cannot prove that.
func (s *Store) CancelBenchmarkRunAndCheckExecution(id uint, reason string) (bool, error) {
	run, err := s.GetBenchmarkRun(id)
	if err != nil {
		return false, err
	}
	return s.cancelBenchmarkRun(run, reason, 0)
}

func (s *Store) cancelBenchmarkRun(run *BenchmarkRun, reason string, tenantID uint) (bool, error) {
	id := run.ID
	if terminalBenchmarkState(run.State) {
		return run.State == "canceled", nil
	}
	now := time.Now().UTC()
	updates := map[string]any{"state": "canceled", "error": reason, "ended_at": now, "updated_at": now}
	publish := func() {
		if s.Bus != nil {
			s.Bus.PublishChange("benchmark", fmt.Sprint(id), "canceled")
		}
	}
	where := func(db *gorm.DB) *gorm.DB {
		q := db.Where("id = ?", id)
		if tenantID != 0 {
			q = q.Where("tenant_id = ?", tenantID)
		}
		return q
	}
	auditChainMu.Lock()
	defer auditChainMu.Unlock()
	if run.State == "queued" {
		changed := false
		err := s.db.Transaction(func(tx *gorm.DB) error {
			result := where(tx.Model(&BenchmarkRun{})).Where("state = ?", "queued").Updates(updates)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				return nil
			}
			changed = true
			if err := releaseTenantReservationsTx(tx, run.TenantID, "benchmark", id, now); err != nil {
				return err
			}
			return appendAuditEventTx(tx, &AuditEvent{TenantID: run.TenantID, ActorTenantID: run.TenantID, Action: "benchmark.cancel", ResourceType: "benchmark", ResourceID: fmt.Sprint(id), ResultCode: "OK"})
		})
		if err != nil {
			return false, err
		}
		if changed {
			publish()
			return false, nil
		}
	}
	changed := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		result := where(tx.Model(&BenchmarkRun{})).Where("state IN ?", []string{"", "pending", "running"}).Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}
		changed = true
		if err := releaseTenantReservationsTx(tx, run.TenantID, "benchmark", id, now); err != nil {
			return err
		}
		return appendAuditEventTx(tx, &AuditEvent{TenantID: run.TenantID, ActorTenantID: run.TenantID, Action: "benchmark.cancel", ResourceType: "benchmark", ResourceID: fmt.Sprint(id), ResultCode: "OK"})
	})
	if err != nil {
		return false, err
	}
	if changed {
		publish()
		return true, nil
	}
	current, err := s.GetBenchmarkRun(id)
	if err != nil {
		return false, err
	}
	return current.State == "canceled", nil
}

func (s *Store) DeleteBenchmarkRun(id uint) error {
	run, err := s.GetBenchmarkRun(id)
	if err != nil {
		return err
	}
	return s.deleteBenchmarkRun(run, 0)
}

// DeleteBenchmarkRunForTenant deletes only a terminal run owned by tenantID.
func (s *Store) DeleteBenchmarkRunForTenant(id, tenantID uint) error {
	if tenantID == 0 {
		return ErrTenantContextRequired
	}
	run, err := s.GetBenchmarkRunForTenant(id, tenantID)
	if err != nil {
		return err
	}
	return s.deleteBenchmarkRun(run, tenantID)
}

func (s *Store) deleteBenchmarkRun(run *BenchmarkRun, tenantID uint) error {
	id := run.ID
	if BenchmarkRunOpen(run.State) {
		return ErrBenchmarkActive
	}
	auditChainMu.Lock()
	defer auditChainMu.Unlock()
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := releaseTenantReservationsTx(tx, run.TenantID, "benchmark", id, time.Now().UTC()); err != nil {
			return err
		}
		if err := tx.Where("run_id = ?", id).Delete(&BenchmarkPoint{}).Error; err != nil {
			return err
		}
		q := tx.Where("id = ?", id)
		if tenantID != 0 {
			q = q.Where("tenant_id = ?", tenantID)
		}
		if err := q.Delete(&BenchmarkRun{}).Error; err != nil {
			return err
		}
		return appendAuditEventTx(tx, &AuditEvent{TenantID: run.TenantID, ActorTenantID: run.TenantID, Action: "benchmark.delete", ResourceType: "benchmark", ResourceID: fmt.Sprint(id), ResultCode: "OK"})
	}); err != nil {
		return err
	}
	if s.Bus != nil {
		s.Bus.PublishChange("benchmark", fmt.Sprint(id), "deleted")
	}
	return nil
}

func (s *Store) ApplyBenchmarkStatus(nodeID uint, st proto.BenchmarkStatus) error {
	run, err := s.GetBenchmarkRun(st.ID)
	if err != nil {
		return err
	}
	if run.LoadOrigin != "server" {
		n, err := s.NodeByID(nodeID)
		if err != nil || n.UUID != run.LoadOrigin {
			return errors.New("benchmark status node mismatch")
		}
	}
	if run.State == "queued" {
		// No executor has seen a queued run: a status naming it is a stale
		// report and moves nothing.
		return nil
	}
	if terminalBenchmarkState(run.State) {
		if run.State == "canceled" && len(st.Warmup) > 0 {
			// Enrich cancellation with completed warmup attempts without reopening the
			// run or replacing the user's cancellation diagnostic and measured points.
			var retained proto.BenchmarkStatus
			if json.Unmarshal([]byte(run.Progress), &retained) == nil {
				retained.Warmup = retainBenchmarkWarmup(retained.Warmup, st.Warmup)
				if err := s.db.Model(&BenchmarkRun{}).Where("id = ? AND state = ? AND progress = ?", run.ID, "canceled", run.Progress).Update("progress", string(mustJSON(retained))).Error; err != nil {
					return err
				}
			}
		}
		// Cancellation is persisted before the executor is stopped. Accept only
		// its final canceled point evidence without reopening the run or
		// overwriting an already retained point.
		if run.State == "canceled" && (st.State == "running" || st.State == "canceled") && len(st.Point) > 0 {
			return s.preserveCanceledBenchmarkPoint(run.ID, st.Point)
		}
		return nil
	}
	if !validBenchmarkTransition(run.State, st.State) {
		return fmt.Errorf("invalid benchmark state transition %q -> %q", run.State, st.State)
	}
	if run.Progress != "" {
		// Measured progress omits the unchanged warmup payload on the control lane.
		// Keep the earlier diagnostic in the existing progress document.
		var previous proto.BenchmarkStatus
		if json.Unmarshal([]byte(run.Progress), &previous) == nil {
			st.Warmup = retainBenchmarkWarmup(previous.Warmup, st.Warmup)
		}
	}
	now := time.Now().UTC()
	updates := map[string]any{"state": st.State, "progress": string(mustJSON(st)), "error": st.Message, "updated_at": now}
	if len(st.Warnings) > 0 {
		var warnings []string
		if run.Warnings != "" {
			_ = json.Unmarshal([]byte(run.Warnings), &warnings)
		}
		seen := make(map[string]bool, len(warnings)+len(st.Warnings))
		for _, warning := range warnings {
			seen[warning] = true
		}
		for _, warning := range st.Warnings {
			if warning != "" && !seen[warning] {
				warnings = append(warnings, warning)
				seen[warning] = true
			}
		}
		updates["warnings"] = string(mustJSON(warnings))
	}
	if st.State == "running" && run.StartedAt == nil {
		updates["started_at"] = now
	}
	if st.State == "done" || st.State == "failed" || st.State == "canceled" {
		updates["ended_at"] = now
	}
	// Claim the transition before changing point evidence. Both writes share
	// one transaction, so a canceled/done/failed run cannot be overwritten by
	// a report that read an earlier active state, even when it carries a point.
	allowed := []string{"", "pending", "running"}
	if st.State == "pending" {
		allowed = []string{"", "pending"}
	}
	applied := false
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&BenchmarkRun{}).
			Where("id = ? AND state IN ?", st.ID, allowed).Updates(updates)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		applied = true
		scoped := &Store{db: tx}
		if len(st.Point) > 0 {
			if p, ok := decodeBenchmarkPoint(st.Point); ok {
				p.RunID = st.ID
				if err := scoped.UpsertBenchmarkPoint(&p); err != nil {
					return err
				}
			}
		}
		if st.State == "running" {
			if err := promoteTenantReservationsTx(tx, run.TenantID, "benchmark", st.ID, now); err != nil {
				return err
			}
		}
		if st.State == "done" || st.State == "failed" {
			points, err := scoped.ListBenchmarkPoints(st.ID)
			if err != nil {
				return err
			}
			if verdict, ok := computeBenchmarkVerdict(run, points, st); ok {
				if err := tx.Model(&BenchmarkRun{}).Where("id = ?", st.ID).
					Update("verdict", string(mustJSON(verdict))).Error; err != nil {
					return err
				}
			}
		}
		if st.State == "done" || st.State == "failed" || st.State == "canceled" {
			if err := releaseTenantReservationsTx(tx, run.TenantID, "benchmark", st.ID, now); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if !applied {
		// Cancellation may have won after the initial read. Only its final
		// partial point is still admissible; ordinary late results are ignored.
		current, err := s.GetBenchmarkRun(st.ID)
		if err != nil {
			return err
		}
		if current.State == "canceled" && (st.State == "running" || st.State == "canceled") && len(st.Point) > 0 {
			return s.preserveCanceledBenchmarkPoint(st.ID, st.Point)
		}
		return nil
	}
	if s.Bus != nil {
		s.Bus.PublishChange("benchmark", fmt.Sprint(st.ID), "status")
	}
	return nil
}

// benchmarkPointWire is the protocol DTO for status.benchmark. It must stay
// separate from the GORM entity because agents use stable snake_case JSON.
type benchmarkPointWire = proto.BenchmarkPointResult

func decodeBenchmarkPoint(raw []byte) (BenchmarkPoint, bool) {
	var w benchmarkPointWire
	var legacy BenchmarkPoint
	if err := json.Unmarshal(raw, &w); err != nil {
		return BenchmarkPoint{}, false
	}
	if err := json.Unmarshal(raw, &legacy); err != nil {
		return BenchmarkPoint{}, false
	}
	if w.Seq == 0 {
		w.Seq = legacy.Seq
	}
	if w.ID == 0 {
		w.ID = legacy.ID
	}
	if w.Concurrency == 0 {
		w.Concurrency = legacy.Concurrency
	}
	if w.TargetISL == 0 {
		w.TargetISL = legacy.TargetISL
	}
	if w.TargetOSL == 0 {
		w.TargetOSL = legacy.TargetOSL
	}
	if w.RequestRate == 0 {
		w.RequestRate = legacy.RequestRate
	}
	if w.Repeat == 0 {
		w.Repeat = legacy.Repeat
	}
	if w.State == "" {
		w.State = legacy.State
	}
	if w.ActualISL == 0 {
		w.ActualISL = legacy.ActualISL
	}
	if w.ActualOSL == 0 {
		w.ActualOSL = legacy.ActualOSL
	}
	if w.InputTokens == 0 {
		w.InputTokens = legacy.InputTokens
	}
	if w.OutputTokens == 0 {
		w.OutputTokens = legacy.OutputTokens
	}
	if w.Success == 0 {
		w.Success = legacy.Success
	}
	if w.Errors == 0 {
		w.Errors = legacy.Errors
	}
	if w.OutputTput == 0 {
		w.OutputTput = legacy.OutputTput
	}
	if w.TotalTput == 0 {
		w.TotalTput = legacy.TotalTput
	}
	if w.MaxOutputTput == 0 {
		w.MaxOutputTput = legacy.MaxOutputTput
	}
	if w.MaxTotalTput == 0 {
		w.MaxTotalTput = legacy.MaxTotalTput
	}
	if w.RequestTput == 0 {
		w.RequestTput = legacy.RequestTput
	}
	if w.AvgTTFT == 0 {
		w.AvgTTFT = legacy.AvgTTFT
	}
	if w.P50TTFT == 0 {
		w.P50TTFT = legacy.P50TTFT
	}
	if w.P99TTFT == 0 {
		w.P99TTFT = legacy.P99TTFT
	}
	if w.AvgTPOT == 0 {
		w.AvgTPOT = legacy.AvgTPOT
	}
	if w.P50TPOT == 0 {
		w.P50TPOT = legacy.P50TPOT
	}
	if w.P99TPOT == 0 {
		w.P99TPOT = legacy.P99TPOT
	}
	if w.AvgLatency == 0 {
		w.AvgLatency = legacy.AvgLatency
	}
	if w.P50Latency == 0 {
		w.P50Latency = legacy.P50Latency
	}
	if w.P99Latency == 0 {
		w.P99Latency = legacy.P99Latency
	}
	if w.DetailPath == "" {
		w.DetailPath = legacy.DetailPath
	}
	if w.StartedAt == nil {
		w.StartedAt = legacy.StartedAt
	}
	if w.EndedAt == nil {
		w.EndedAt = legacy.EndedAt
	}
	if len(w.LongTail) == 0 && legacy.LongTail != "" {
		w.LongTail = json.RawMessage(legacy.LongTail)
	}
	if w.Seq <= 0 {
		return BenchmarkPoint{}, false
	}
	p := BenchmarkPoint{ID: w.ID, Seq: w.Seq, Concurrency: w.Concurrency, TargetISL: w.TargetISL, TargetOSL: w.TargetOSL, RequestRate: w.RequestRate, Repeat: w.Repeat, State: w.State, ActualISL: w.ActualISL, ActualOSL: w.ActualOSL, InputTokens: w.InputTokens, OutputTokens: w.OutputTokens, Success: w.Success, Errors: w.Errors, OutputTput: w.OutputTput, TotalTput: w.TotalTput, MaxOutputTput: w.MaxOutputTput, MaxTotalTput: w.MaxTotalTput, RequestTput: w.RequestTput, AvgTTFT: w.AvgTTFT, P50TTFT: w.P50TTFT, P99TTFT: w.P99TTFT, AvgTPOT: w.AvgTPOT, P50TPOT: w.P50TPOT, P99TPOT: w.P99TPOT, AvgLatency: w.AvgLatency, P50Latency: w.P50Latency, P99Latency: w.P99Latency, DetailPath: w.DetailPath, StartedAt: w.StartedAt, EndedAt: w.EndedAt}
	if len(w.LongTail) > 0 {
		p.LongTail = string(w.LongTail)
	}
	return p, true
}
