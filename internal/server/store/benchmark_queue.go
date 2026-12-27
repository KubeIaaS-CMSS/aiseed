package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/benchqueue"
	benchmeta "aiseed.ai/aiseed/pkg/bench"
)

// BenchmarkConflictPolicy is what a create does when the new run conflicts
// with a run not yet finished (ADR 0097 decision 2). It is not stored: the
// run's state, or its BENCHMARK_CONFLICT_OVERRIDDEN warning, says which one
// was chosen.
type BenchmarkConflictPolicy string

const (
	// BenchmarkConflictRefuse creates nothing and returns the conflict.
	BenchmarkConflictRefuse BenchmarkConflictPolicy = "refuse"
	// BenchmarkConflictQueue creates the run queued.
	BenchmarkConflictQueue BenchmarkConflictPolicy = "queue"
	// BenchmarkConflictStart creates the run pending anyway and records the
	// override on it.
	BenchmarkConflictStart BenchmarkConflictPolicy = "start"
)

// Valid reports whether p is one of the three policies.
func (p BenchmarkConflictPolicy) Valid() bool {
	return p == BenchmarkConflictRefuse || p == BenchmarkConflictQueue || p == BenchmarkConflictStart
}

// BenchmarkConflictError is a refused create: where the run would have
// queued and the runs that hold it back.
type BenchmarkConflictError struct {
	Standing benchqueue.Standing
	// Conflicts counts every open run the new one conflicts with; the
	// blockers name only the oldest of each kind.
	Conflicts int
}

// SameOrigin reports whether the oldest run holding the new one back
// generates load from the same place.
func (e *BenchmarkConflictError) SameOrigin() bool {
	return e.Standing.Blockers[0].Kind == benchqueue.KindLoadOrigin
}

func (e *BenchmarkConflictError) Error() string {
	first := e.Standing.Blockers[0]
	return fmt.Sprintf("benchmark conflicts with run %d (%s)", first.RunID, first.Kind)
}

// CreateBenchmarkRun creates a run, deciding in the same write transaction
// whether it may start (ADR 0097 decision 4): the open runs are read and the
// queue rule applied there, and the store's writer is taken when the
// transaction begins, so two creates arriving together cannot both see no
// conflict. Admitted, the run is pending with AdmittedAt equal to CreatedAt;
// held back, policy decides: refuse returns *BenchmarkConflictError, queue
// creates it queued, start creates it pending with the override recorded.
//
// A write that finds the writer busy is retried whole, up to
// benchmarkCreateAttempts times, rather than returned to the user: the
// transaction changed nothing, and each attempt reads the open runs and
// decides again from the run as the caller passed it.
//
// A run whose State the caller already set is a recorded run (a fixture, a
// restored row): it is inserted as it is, neither admitted nor queued.
func (s *Store) CreateBenchmarkRun(run *BenchmarkRun, policy BenchmarkConflictPolicy) (*BenchmarkRun, error) {
	if run.TenantID == 0 {
		tenant, err := ensureDefaultTenant(s.db)
		if err != nil {
			return nil, err
		}
		run.TenantID = tenant.ID
	}
	if !policy.Valid() {
		return nil, fmt.Errorf("unknown benchmark conflict policy %q", policy)
	}
	if run.DetailCapMB <= 0 {
		run.DetailCapMB = benchmeta.DefaultDetailCapMB
	}
	if run.DetailCapMB > benchmeta.MaxDetailCapMB {
		run.DetailCapMB = benchmeta.MaxDetailCapMB
	}
	recorded := run.State != ""
	given := *run
	var err error
	auditChainMu.Lock()
	defer auditChainMu.Unlock()
	for attempt := 1; attempt <= benchmarkCreateAttempts; attempt++ {
		// What a transaction that did not commit decided, and the id its
		// insert took, belong to it.
		*run = given
		err = s.db.Transaction(func(tx *gorm.DB) error {
			if err := requirePriorityClass(tx, run.PriorityClass); err != nil {
				return err
			}
			if !recorded {
				if err := admitNewBenchmarkRun(tx, run, policy); err != nil {
					return err
				}
			}
			if err := tx.Create(run).Error; err != nil {
				return err
			}
			if BenchmarkRunOpen(run.State) {
				state := QuotaReservationRunning
				if run.State == "queued" || run.State == "pending" {
					state = QuotaReservationReserved
				}
				if err := reserveTenantResourcesTxState(tx, run.TenantID, "benchmark", run.ID, benchmarkQuotaAmounts(run.NumGPUs), time.Now().UTC(), state); err != nil {
					return err
				}
			}
			return appendAuditEventTx(tx, &AuditEvent{TenantID: run.TenantID, ActorTenantID: run.TenantID, Action: "benchmark.create", ResourceType: "benchmark", ResourceID: fmt.Sprint(run.ID), ResultCode: "OK", Details: auditDetails(map[string]any{"gpu_count": run.NumGPUs, "state": run.State})})
		})
		if err == nil || !s.writerBusy(err) {
			break
		}
	}
	if err != nil {
		*run = given
		return nil, err
	}
	if s.Bus != nil {
		s.Bus.PublishChange("benchmark", fmt.Sprint(run.ID), "created")
	}
	return run, nil
}

// benchmarkCreateAttempts bounds how often a create whose writer was busy is
// run again before the busy answer is returned.
const benchmarkCreateAttempts = 3

// admitNewBenchmarkRun sets the state a new run takes, in the create's
// transaction.
func admitNewBenchmarkRun(tx *gorm.DB, run *BenchmarkRun, policy BenchmarkConflictPolicy) error {
	open, err := openBenchmarkRuns(tx)
	if err != nil {
		return err
	}
	self, err := resolveBenchmarkTargetNodes(tx, []BenchmarkRun{*run})
	if err != nil {
		return err
	}
	candidate := self[0].QueueRun()
	standing := benchqueue.Evaluate(queueRuns(open)).Place(candidate)
	now := time.Now().UTC()
	run.CreatedAt = now
	switch {
	case standing.Admit:
		run.State, run.AdmittedAt = "pending", &now
	case policy == BenchmarkConflictRefuse:
		conflicts := 0
		for _, other := range open {
			if benchqueue.Conflict(candidate, other.QueueRun()) != "" {
				conflicts++
			}
		}
		return &BenchmarkConflictError{Standing: standing, Conflicts: conflicts}
	case policy == BenchmarkConflictQueue:
		run.State = "queued"
	default:
		run.State, run.AdmittedAt = "pending", &now
		run.Warnings = string(mustJSON(appendWarning(run.Warnings, proto.BenchmarkWarningConflictOverridden)))
	}
	return nil
}

// appendWarning adds code to a run's warnings document unless it is there.
func appendWarning(raw, code string) []string {
	var warnings []string
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &warnings)
	}
	for _, w := range warnings {
		if w == code {
			return warnings
		}
	}
	return append(warnings, code)
}

// CountQueuedBenchmarkRuns counts the queued runs over the state index: the
// admission loop's check that there is anything to do.
func (s *Store) CountQueuedBenchmarkRuns() (int64, error) {
	var n int64
	return n, queuedBenchmarkRunsQuery(s.reader()).Count(&n).Error
}

// queuedBenchmarkRunsQuery is the queued runs, over the state index: what an
// admission round with nothing queued reads, and all it reads.
func queuedBenchmarkRunsQuery(db *gorm.DB) *gorm.DB {
	return db.Model(&BenchmarkRun{}).Where("state = ?", "queued")
}

// BenchmarkAdmission is one queued run the admission loop found admissible,
// with the target snapshot it took for it and the warnings to add (ADR 0097
// decision 5).
type BenchmarkAdmission struct {
	RunID          uint
	TargetSnapshot string
	Warnings       []string
	// InstanceUUID, when set, replaces the instance a gateway run names to
	// describe its deployment: the one it named is gone, this one serves now.
	InstanceUUID string
	// NumGPUs refreshes the managed target count; nil preserves external input.
	NumGPUs *int
}

// BenchmarkTargetGone is a queued run whose target no longer exists.
type BenchmarkTargetGone struct {
	RunID uint
	// What is deployment, instance or node; ID names it.
	What string
	ID   string
}

// BenchmarkAdmissionRound is what one round of the admission loop asks the
// store to write.
type BenchmarkAdmissionRound struct {
	// Now is the admitting server's clock: the admission time, and the
	// reference for the wait limit.
	Now               time.Time
	MaxWait           time.Duration
	Admit             []BenchmarkAdmission
	Gone              []BenchmarkTargetGone
	CredentialExpired []BenchmarkCredentialExpired
}

// BenchmarkCredentialExpired is a gateway credential definitively refused at admission.
type BenchmarkCredentialExpired struct {
	RunID  uint
	Reason string
}

// BenchmarkAdmissionOutcome is what a round changed.
type BenchmarkAdmissionOutcome struct {
	// Admitted are the runs now pending, with the load origin that will
	// execute them.
	Admitted []ActiveBenchmarkRun
	Expired  []uint
	Failed   []uint
}

// AdmitBenchmarkRuns writes one admission round in one write transaction
// (ADR 0097 decision 4): queued runs past the wait limit end canceled,
// queued runs whose target is gone end failed, and each candidate still
// admissible under the rule, re-applied here to what the transaction reads,
// moves to pending with its snapshot. Every change is conditional on the run
// still being queued, so two loops writing one database admit a run once. A
// candidate no longer admissible stays queued; its snapshot is dropped.
func (s *Store) AdmitBenchmarkRuns(round BenchmarkAdmissionRound) (BenchmarkAdmissionOutcome, error) {
	var out BenchmarkAdmissionOutcome
	now := round.Now.UTC()
	err := s.db.Transaction(func(tx *gorm.DB) error {
		out = BenchmarkAdmissionOutcome{}
		open, err := openBenchmarkRuns(tx)
		if err != nil {
			return err
		}
		for _, run := range open {
			if run.State != "queued" || run.CreatedAt.After(now.Add(-round.MaxWait)) {
				continue
			}
			ended, err := endQueuedBenchmarkRun(tx, run.ID, "canceled", now, BenchmarkErrorQueueExpired, "", "")
			if err != nil {
				return err
			}
			if ended {
				out.Expired = append(out.Expired, run.ID)
			}
		}
		for _, gone := range round.Gone {
			ended, err := endQueuedBenchmarkRun(tx, gone.RunID, "failed", now, BenchmarkErrorTargetGone, proto.BenchmarkQueueTarget(gone.What), "")
			if err != nil {
				return err
			}
			if ended {
				out.Failed = append(out.Failed, gone.RunID)
			}
		}
		for _, lapsed := range round.CredentialExpired {
			ended, err := endQueuedBenchmarkRun(tx, lapsed.RunID, "failed", now, BenchmarkErrorCredentialExpired, "", lapsed.Reason)
			if err != nil {
				return err
			}
			if ended {
				out.Failed = append(out.Failed, lapsed.RunID)
			}
		}
		if len(round.Admit) == 0 {
			return nil
		}
		if len(out.Expired)+len(out.Failed) > 0 {
			if open, err = openBenchmarkRuns(tx); err != nil {
				return err
			}
		}
		queue := benchqueue.Evaluate(queueRuns(open))
		byID := make(map[uint]ActiveBenchmarkRun, len(open))
		for _, run := range open {
			byID[run.ID] = run
		}
		for _, admission := range round.Admit {
			standing, ok := queue.Standing(admission.RunID)
			if !ok || !standing.Admit {
				continue
			}
			updates := map[string]any{"state": "pending", "admitted_at": now, "target_snapshot": admission.TargetSnapshot, "updated_at": now}
			if admission.NumGPUs != nil {
				updates["num_gp_us"] = *admission.NumGPUs
			}
			if admission.InstanceUUID != "" {
				updates["instance_uuid"] = admission.InstanceUUID
			}
			activeRun := byID[admission.RunID]
			var runRow BenchmarkRun
			if err := tx.First(&runRow, admission.RunID).Error; err != nil {
				return err
			}
			if admission.NumGPUs != nil && *admission.NumGPUs != runRow.NumGPUs {
				amounts := benchmarkQuotaAmounts(*admission.NumGPUs)
				if err := reserveTenantResourcesTxState(tx, runRow.TenantID, "benchmark", runRow.ID, amounts, now, QuotaReservationReserved); err != nil {
					var exceeded *QuotaExceededError
					if errors.As(err, &exceeded) {
						failed := map[string]any{
							"state": "failed", "error": "QUOTA_EXCEEDED", "verdict": string(mustJSON(BenchmarkVerdict{Kind: "failed"})),
							"ended_at": now, "updated_at": now,
							"progress": string(mustJSON(proto.BenchmarkStatus{ID: runRow.ID, State: "failed", Code: "QUOTA_EXCEEDED"})),
						}
						result := tx.Model(&BenchmarkRun{}).Where("id = ? AND state = ?", runRow.ID, "queued").Updates(failed)
						if result.Error != nil {
							return result.Error
						}
						if result.RowsAffected > 0 {
							if err := releaseTenantReservationsTx(tx, runRow.TenantID, "benchmark", runRow.ID, now); err != nil {
								return err
							}
							out.Failed = append(out.Failed, runRow.ID)
						}
						continue
					}
					return err
				}
			}
			result := tx.Model(&BenchmarkRun{}).Where("id = ? AND state = ?", admission.RunID, "queued").Updates(updates)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				continue
			}
			if err := (&Store{db: tx}).mergeBenchmarkWarnings(admission.RunID, admission.Warnings); err != nil {
				return err
			}
			activeRun.State = "pending"
			out.Admitted = append(out.Admitted, activeRun)
		}
		return nil
	})
	if err != nil {
		return BenchmarkAdmissionOutcome{}, err
	}
	if s.Bus != nil {
		for _, run := range out.Admitted {
			s.Bus.PublishChange("benchmark", fmt.Sprint(run.ID), "admitted")
		}
		for _, id := range append(append([]uint(nil), out.Expired...), out.Failed...) {
			s.Bus.PublishChange("benchmark", fmt.Sprint(id), "status")
		}
	}
	return out, nil
}

// endQueuedBenchmarkRun ends a run that is still queued with code and its
// typed target kind, stored as the run's progress document.
func endQueuedBenchmarkRun(tx *gorm.DB, id uint, state string, now time.Time, code string, missing proto.BenchmarkQueueTarget, credentialReason string) (bool, error) {
	updates := map[string]any{
		"state": state, "error": code, "ended_at": now, "updated_at": now,
		"progress": string(mustJSON(proto.BenchmarkStatus{ID: id, State: state, Code: code, QueueMissingTarget: missing, QueueCredentialReason: credentialReason})),
	}
	if state == "failed" {
		updates["verdict"] = string(mustJSON(BenchmarkVerdict{Kind: "failed"}))
	}
	result := tx.Model(&BenchmarkRun{}).Where("id = ? AND state = ?", id, "queued").Updates(updates)
	if result.Error != nil || result.RowsAffected == 0 {
		return result.RowsAffected > 0, result.Error
	}
	if err := transitionBenchmarkQuotaTx(tx, id, now, false); err != nil {
		return false, err
	}
	return true, nil
}
