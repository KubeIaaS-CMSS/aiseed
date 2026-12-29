package store

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/bus"
)

// ---- instances ----

// Event kinds carried in InstanceEvent.Kind. The schema reserved `schedule`
// from the start; it had no writer until scheduling outcomes were recorded, so
// a deployment that could never be placed left no trace the API could reach.
const (
	EventKindSchedule = "schedule"
)

// Scheduling event codes. Stable and locale-independent: the human-readable
// text is the client's job (internal/server/messages).
const (
	// EventDeploymentUnschedulable: the scheduler ran and produced no placement.
	// Params carry the scheduler's own blocked reason, verbatim.
	EventDeploymentUnschedulable = "DEPLOYMENT_UNSCHEDULABLE"
	// EventUnitRetryExhausted: a unit spent its retry budget and the
	// controller stopped rebuilding it (ADR 0029). Recorded once, on the
	// unit's newest failed attempt. Params: attempts, reason.
	EventUnitRetryExhausted = "UNIT_RETRY_EXHAUSTED"
	// EventUnitRetried: an operator gave a unit its retry budget back.
	// Params: role, unit, attempts.
	EventUnitRetried = "UNIT_RETRIED"
	// EventReplicaRebuilt: the controller started a replica again after its
	// previous attempt failed, within the unit's retry budget (ADR 0029).
	// Recorded once per rebuild, so at most the budget per unit. Params:
	// role (PD only), replica (1-based), attempt, reason (the failed attempt's
	// message, shortened), node (the leader's node name).
	EventReplicaRebuilt = "REPLICA_REBUILT"
)

// CreateInstance persists a scheduled instance with its desired spec.
func (s *Store) CreateInstance(i *Instance) (*Instance, error) {
	var created InstanceEvent
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		var err error
		created, err = s.createInstance(tx, i)
		return err
	}); err != nil {
		return nil, err
	}
	s.observe(created, nil)
	s.Bus.PublishChange("instance", i.UUID, "created")
	return i, nil
}

// createInstance writes the instance and its INSTANCE_CREATED event, which it
// returns for the caller to observe once the transaction commits.
func (s *Store) createInstance(tx *gorm.DB, i *Instance) (InstanceEvent, error) {
	if i == nil {
		return InstanceEvent{}, errors.New("nil instance")
	}
	if i.State == "" {
		i.State = proto.InstPending
	}
	if i.DeploymentID != 0 && proto.InstanceFillsReplica(i.State) {
		var dep Deployment
		if err := tx.Select("expansion_blocked").Take(&dep, i.DeploymentID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return InstanceEvent{}, ErrNotFound
			}
			return InstanceEvent{}, err
		}
		if dep.ExpansionBlocked {
			return InstanceEvent{}, ErrDeploymentExpansionBlocked
		}
	}
	if err := stampDeploymentSleep(tx, i); err != nil {
		return InstanceEvent{}, err
	}
	if err := tx.Create(i).Error; err != nil {
		return InstanceEvent{}, err
	}
	ev := InstanceEvent{InstanceID: i.ID, InstanceUUID: i.UUID, DeploymentID: i.DeploymentID}
	if err := addEventTo(tx, &ev, "state", instanceEventCreated, map[string]any{"state": i.State}); err != nil {
		return InstanceEvent{}, err
	}
	return ev, nil
}

// InstanceByUUID loads an instance. Reads through the read pool (see
// Store.reader): most callers are pure lookups (API detail views, the
// metrics-ingest deployment-label resolver), and the pre-write reads inside
// this package's own instance-mutating methods are safe against it too —
// under WAL a fresh read always observes every write already committed on
// the writer connection, so routing this off the single writer connection
// only removes read/write queuing, never a correctness guarantee.
func (s *Store) InstanceByUUID(uuid string) (*Instance, error) {
	var i Instance
	err := s.reader().Where("uuid = ?", uuid).First(&i).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &i, err
}

// InstancesForNode lists a node's non-stopped instances.
func (s *Store) InstancesForNode(nodeID uint) ([]Instance, error) {
	var is []Instance
	err := s.db.Where("node_id = ?", nodeID).Find(&is).Error
	return is, err
}

// InstancesForDeployment lists a deployment's instances.
func (s *Store) InstancesForDeployment(depID uint) ([]Instance, error) {
	var is []Instance
	err := s.db.Where("deployment_id = ?", depID).Order("id desc").Find(&is).Error
	return is, err
}

// InstancesForDeployments lists the deployments' instances in the order
// ListInstances and InstancesForDeployment share, newest first.
func (s *Store) InstancesForDeployments(ids []uint) ([]Instance, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var is []Instance
	err := s.reader().Where("deployment_id IN ?", ids).Order("id desc").Find(&is).Error
	return is, err
}

// ListInstances returns all instances. RuntimeObservation is a snapshot of
// the OCI view read only by the single-instance launch-facts endpoint; the
// list DTO needs the other text columns (spec, measured, schedule, failure).
func (s *Store) ListInstances() ([]Instance, error) {
	var is []Instance
	err := s.reader().Omit("runtime_observation").Order("id desc").Find(&is).Error
	return is, err
}

// UpdateInstanceStatus applies an agent status.instance report.
func (s *Store) UpdateInstanceStatus(st proto.InstanceStatus) error {
	inst, err := s.InstanceByUUID(st.UUID)
	if err != nil {
		return err
	}
	return s.updateInstanceStatus(inst, st)
}

// UpdateInstanceStatusFromNode applies a report only when its authenticated
// session node owns the instance. The hub separately keeps the current-session
// check atomic with this call.
func (s *Store) UpdateInstanceStatusFromNode(nodeID uint, st proto.InstanceStatus) error {
	inst, err := s.InstanceByUUID(st.UUID)
	if err != nil {
		return err
	}
	if nodeID == 0 || inst.NodeID != nodeID {
		return ErrNotFound
	}
	return s.updateInstanceStatus(inst, st)
}

func (s *Store) updateInstanceStatus(inst *Instance, st proto.InstanceStatus) error {
	updates := map[string]any{}
	if st.State != "" {
		updates["state"] = st.State
		updates["container_id"] = st.ContainerID
		updates["message"] = st.Message
		updates["runtime_failure"] = storedRuntimeFailure(st.RuntimeFailure)
		updates["phase"] = st.Phase
		updates["progress"] = st.Progress
		updates["bytes_done"] = st.BytesDone
		updates["bytes_total"] = st.BytesTotal
		updates["rate_bps"] = st.RateBPS
		updates["direct_addr"] = st.DirectAddr
		// A running report is the agent's authoritative health result, including
		// the probed sleep level after a reconnect. Progress reports carry no
		// trustworthy level and must leave the observed value alone.
		if st.State == proto.InstRunning || st.Phase == proto.PhaseSleep {
			updates["sleep_level"] = st.SleepLevel
		}
		// A sleep the agent measured replaces the last measurement; a report
		// without one (a later probe, an older agent) keeps it.
		if st.SleepLevel > 0 && st.SleepResidueBytes > 0 {
			updates["sleep_residue_bytes"] = st.SleepResidueBytes
		}
		// A new process holds no host buffer yet; once an L1 sleep pinned one,
		// it stays until the process goes. An adopting agent (after its own
		// restart) does not know and reports none, which must not clear it:
		// only a report of a process starting does.
		switch {
		case st.State == proto.InstPending || st.State == proto.InstPulling || st.State == proto.InstStarting:
			updates["l1_host_buffer_held"] = false
		case st.L1HostBufferHeld && (st.State == proto.InstRunning || st.Phase == proto.PhaseSleep):
			updates["l1_host_buffer_held"] = true
		}
	}
	if len(st.Ports) > 0 {
		updates["ports"] = jsonStr(st.Ports)
	}
	if len(st.Measured) > 0 {
		updates["measured"] = measuredAfterReport(inst, st)
	}
	if st.OpenAPIPaths != nil {
		served := false
		for _, path := range *st.OpenAPIPaths {
			if path == "/v1/audio/transcriptions" {
				served = true
				break
			}
		}
		updates["transcription_served"] = served
	}
	if st.RuntimeObservation != nil {
		observation, err := json.Marshal(st.RuntimeObservation)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		updates["runtime_observation"] = string(observation)
		updates["runtime_observation_received_at"] = now
		// The image the container was created from is what the replica runs,
		// whichever registry it came from and whether or not the catalog
		// knows it: comparing replicas reads this. Only a content digest
		// identifies it: nerdctl reports the image's name in that field, which
		// every replica of a deployment shares whatever it runs.
		if imageID := strings.TrimSpace(st.RuntimeObservation.Container.ImageID); strings.HasPrefix(imageID, "sha256:") {
			updates["image_digest_id"] = imageID
		}
	}
	if len(st.GPUIdents) > 0 {
		if err := s.rebindReportedCards(inst, st.GPUIdents, updates); err != nil {
			return err
		}
	}
	if len(updates) == 0 {
		return nil
	}
	// A failed sleep transition keeps its full GPU claim until the agent
	// confirms the engine is gone (the ledger cannot tell how much it still
	// holds). The failed row itself stays - it is a spent attempt of its unit -
	// so the confirmation is recorded by ending its sleep phase, which is what
	// releases the claim.
	if inst.State == proto.InstFailed && inst.Phase == proto.PhaseSleep && st.State == proto.InstStopped {
		res := s.db.Model(&Instance{}).Where("id = ? AND state = ? AND phase = ?", inst.ID, proto.InstFailed, proto.PhaseSleep).Update("phase", "")
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected > 0 {
			s.Bus.PublishChange("instance", inst.UUID, "status")
			s.Bus.PublishChange("deployment", uintKey(inst.DeploymentID), "status")
		}
		return nil
	}
	prev, prevPhase, prevSleep := inst.State, inst.Phase, inst.SleepLevel
	sleepLevelReported := st.State == proto.InstRunning || st.Phase == proto.PhaseSleep
	sleepLevelChanged := sleepLevelReported && st.State == proto.InstRunning && inst.SleepLevel != st.SleepLevel
	if inst.State == proto.InstRemoving && st.State != proto.InstRemoving && st.State != proto.InstStopped {
		return nil
	}
	// A draining instance stays draining whatever its engine reports until it
	// is gone: a crash while it finishes its requests must not read as a failed
	// attempt of the replica that already has a replacement.
	if inst.State == proto.InstDraining && st.State != proto.InstStopped {
		return nil
	}
	// Agent reports can be in flight while the controller retires an instance.
	// Once the store contains a terminal/server-owned state, a delayed pulling,
	// running, or teardown-stopped report must not resurrect or downgrade that
	// generation. The state predicate is deliberately part of the UPDATE (not
	// just the InstanceByUUID read above), so the controller wins even when its
	// SetInstanceState races between this method's read and write.
	blockedStates := proto.InstanceFinishedStates()
	if st.State != proto.InstStopped && st.State != proto.InstRemoving {
		blockedStates = append(blockedStates, proto.InstRemoving)
	}
	if st.State != proto.InstStopped {
		blockedStates = append(blockedStates, proto.InstDraining)
	}
	var rowsAffected int64
	rolledBack := false
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		updateQuery := tx.Model(&Instance{}).Where("id = ? AND state NOT IN ?", inst.ID, blockedStates)
		if st.State == proto.InstStopped && (inst.State == proto.InstFailed || inst.State == proto.InstPendingRemoval) {
			var dep Deployment
			if depErr := tx.First(&dep, inst.DeploymentID).Error; depErr == nil && (dep.State == DeployStopped || dep.State == DeployDeleting) {
				updateQuery = tx.Model(&Instance{}).Where("id = ? AND state IN ?", inst.ID, []string{inst.State, proto.InstRemoving})
			}
		}
		result := updateQuery.Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		rowsAffected = result.RowsAffected
		if rowsAffected == 0 {
			return nil
		}
		var err error
		rolledBack, err = rollbackSleepIntent(tx, inst, st)
		if err != nil {
			return err
		}
		if rolledBack {
			return addEventTo(tx, &InstanceEvent{InstanceID: inst.ID, InstanceUUID: inst.UUID, DeploymentID: inst.DeploymentID}, "sleep", instanceEventSleepResult, map[string]any{"result": "failed_rollback", "target": *st.SleepTarget, "actual": st.SleepLevel, "detail": st.Message})
		}
		return nil
	}); err != nil {
		return err
	}
	if rowsAffected == 0 {
		return nil
	}
	// The change is announced below, after more writes; a reader that trusts
	// the instance generation must stop trusting it now (Bus.Advance).
	_, rebound := updates["GPUIdents"]
	if rebound || rolledBack || (st.State != "" && (prev != st.State || prevPhase != st.Phase || st.SleepLevel != prevSleep)) {
		s.Bus.Advance("instance")
	}
	if sleepLevelChanged {
		s.AddInstanceEventCode(inst, "sleep", instanceEventSleepResult, map[string]any{"result": "applied", "level": st.SleepLevel})
	}
	if rolledBack {
		s.Bus.PublishChange("deployment", uintKey(inst.DeploymentID), "sleep-rollback")
	}
	// An event is a milestone, not a sample. A pull emits thousands of reports
	// whose only difference is the message text and the byte counters; those
	// belong in the columns just updated above, which are overwritable. Only a
	// change of state or phase appends a row, and that row carries the summary
	// of the phase it ends, so the timeline says more with twenty rows than the
	// old one said with seventy thousand.
	if st.State != "" && (prev != st.State || prevPhase != st.Phase) {
		params := withEventFailure(map[string]any{
			"state": st.State, "phase": st.Phase, "detail": st.Message,
			"progress": st.Progress, "bytes_done": st.BytesDone, "bytes_total": st.BytesTotal, "rate_bps": st.RateBPS,
		}, st.RuntimeFailure)
		s.addPhaseSummary(params, inst, prev, prevPhase)
		s.AddInstanceEventCode(inst, "state", instanceEventStatusUpdated, params)
		if prev != st.State && (st.State == proto.InstRunning || st.State == proto.InstStopped) {
			s.touchInstanceModelFiles(inst)
		}
		if st.State == proto.InstFailed && st.RuntimeFailure != nil && st.RuntimeFailure.Code == proto.ErrorModelPathMissing {
			s.retractMissingModelFiles(inst, st.RuntimeFailure.Resource)
		}
		s.Bus.PublishChange("instance", st.UUID, st.State)
		return nil
	}
	if st.State != "" && st.SleepLevel != prevSleep {
		s.Bus.PublishChange("instance", st.UUID, "sleep")
		return nil
	}
	s.Bus.PublishChange("instance", st.UUID, bus.ReasonProgress)
	return nil
}

// addPhaseSummary folds the phase that just ended into the row that ends it.
//
// inst holds the instance as it was before this report was applied, so its
// counters are the last values the finished phase reached. The duration is
// measured from the event that opened that phase, which is the previous
// milestone row - there is no per-phase timestamp column and none is needed.
func (s *Store) addPhaseSummary(params map[string]any, inst *Instance, prevState, prevPhase string) {
	if inst == nil || (prevState == "" && prevPhase == "") {
		return
	}
	params["prev_state"], params["prev_phase"] = prevState, prevPhase
	params["prev_bytes_done"], params["prev_bytes_total"] = inst.BytesDone, inst.BytesTotal
	var last InstanceEvent
	err := s.db.Where("instance_id = ?", inst.ID).Order("id desc").First(&last).Error
	if err != nil || last.CreatedAt.IsZero() {
		return
	}
	elapsed := time.Since(last.CreatedAt.UTC())
	if elapsed < 0 {
		return
	}
	params["prev_duration_ms"] = elapsed.Milliseconds()
	if seconds := elapsed.Seconds(); seconds > 0 && inst.BytesDone > 0 {
		params["prev_rate_bps"] = int64(float64(inst.BytesDone) / seconds)
	}
}

// DeleteInstance removes an instance (after the agent confirms teardown).
func (s *Store) DeleteInstance(uuid string) error {
	inst, err := s.InstanceByUUID(uuid)
	if err != nil {
		return err
	}
	var removals []InstanceEvent
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		var err error
		removals, err = deleteInstanceRecords(tx, inst)
		return err
	}); err != nil {
		return err
	}
	for _, ev := range removals {
		s.observe(ev, nil)
	}
	s.Bus.PublishChange("instance", uuid, "deleted")
	return nil
}

// deleteInstanceRecords removes an instance row and its per-instance payloads.
//
// Instance events are deliberately NOT deleted: they are append-only history,
// not current state. Deleting a deployment says something about the live
// configuration, not about whether the failure it recorded ever happened - and
// the log store already keeps its copy regardless, so erasing the events left
// the logs of a failure without the events that explain it. Retention bounds
// the table instead (see RetentionSweep).
//
// It returns the INSTANCE_REMOVED event it wrote, if any, for the caller to
// observe once the transaction commits.
func deleteInstanceRecords(tx *gorm.DB, inst *Instance) ([]InstanceEvent, error) {
	if err := tx.Where("instance_id = ?", inst.ID).Delete(&InstanceModelFile{}).Error; err != nil {
		return nil, err
	}
	removed, err := recordInstanceRemoved(tx, inst)
	if err != nil {
		return nil, err
	}
	if err := tx.Delete(&Instance{}, inst.ID).Error; err != nil {
		return nil, err
	}
	return removed, settleReplicaQuotaTx(tx, inst.DeploymentID)
}

// AddInstanceEvent appends a timeline entry.
func (s *Store) AddInstanceEvent(instanceID uint, kind, message, data string) {
	_ = s.db.Create(&InstanceEvent{
		InstanceID: instanceID, Kind: kind, Message: message, Data: data,
		CreatedAt: time.Now().UTC(),
	}).Error
}

// AddInstanceEventCode appends a locale-independent timeline event. Params are
// stored as JSON in Data so old rows and old clients retain their Message/Data
// contract without a bulk migration.
//
// The instance's UUID and deployment are copied onto the row. The row outlives
// the instance, so it has to be readable without joining back to a table that
// may no longer have the answer.
func (s *Store) AddInstanceEventCode(inst *Instance, kind, code string, params map[string]any) {
	if inst == nil {
		return
	}
	s.addEvent(&InstanceEvent{
		InstanceID: inst.ID, InstanceUUID: inst.UUID, DeploymentID: inst.DeploymentID,
	}, kind, code, params)
}

// AddDeploymentEventCode appends a timeline entry for a deployment that has no
// instance yet. Scheduling outcomes are decided before any instance exists,
// which is exactly the case this exists for - without it, a deployment that
// could never be placed left no trace anywhere the API could reach.
func (s *Store) AddDeploymentEventCode(deploymentID uint, kind, code string, params map[string]any) {
	if deploymentID == 0 {
		return
	}
	s.addEvent(&InstanceEvent{DeploymentID: deploymentID}, kind, code, params)
}

func (s *Store) addEvent(ev *InstanceEvent, kind, code string, params map[string]any) {
	params, cards := s.schedulingPlacement(code, ev.InstanceUUID, params)
	if addEventTo(s.db, ev, kind, code, params) == nil {
		if kind == EventKindSchedule {
			s.scheduleEvents.Add(1)
		}
		s.observe(*ev, cards)
	}
}

// ScheduleEventCount counts the scheduling events (placement refusals,
// retries given up) this store has written. They publish nothing on the bus,
// but a deployment list shows them: deployment.Lists reads the count to know
// its rows are stale.
func (s *Store) ScheduleEventCount() uint64 { return s.scheduleEvents.Load() }

func addEventTo(tx *gorm.DB, ev *InstanceEvent, kind, code string, params map[string]any) error {
	data, err := json.Marshal(params)
	if err != nil {
		return err
	}
	ev.Kind = kind
	ev.Code = strings.TrimSpace(code)
	ev.Data = string(data)
	ev.CreatedAt = time.Now().UTC()
	return tx.Create(ev).Error
}

// InstanceEvents returns an instance's timeline (oldest first).
func (s *Store) InstanceEvents(instanceID uint, limit int) ([]InstanceEvent, error) {
	var evs []InstanceEvent
	q := s.db.Where("instance_id = ?", instanceID).Order("id asc")
	if limit > 0 {
		q = q.Limit(limit)
	}
	err := q.Find(&evs).Error
	return evs, err
}

// InstanceEventsByUUID returns an instance's raw timeline, oldest first,
// addressed by the same UUID the API uses. Unlike InstanceEvents it does not
// need the instance row to still exist, which is the point: the history of a
// deleted deployment stays readable.
//
// The API reads InstanceTimeline instead: unfolded, oldest-first rows are what
// made a busy instance's timeline unreadable. This stays for callers that need
// every row exactly as written.
func (s *Store) InstanceEventsByUUID(uuid string, limit int) ([]InstanceEvent, error) {
	if uuid == "" {
		return nil, nil
	}
	var evs []InstanceEvent
	q := s.db.Where("instance_uuid = ?", uuid).Order("id asc")
	if limit > 0 {
		q = q.Limit(limit)
	}
	err := q.Find(&evs).Error
	return evs, err
}

// DeploymentEvents returns a deployment's whole timeline, including entries
// recorded before any instance existed (oldest first).
func (s *Store) DeploymentEvents(deploymentID uint, limit int) ([]InstanceEvent, error) {
	if deploymentID == 0 {
		return nil, nil
	}
	var evs []InstanceEvent
	q := s.db.Where("deployment_id = ?", deploymentID).Order("id asc")
	if limit > 0 {
		q = q.Limit(limit)
	}
	err := q.Find(&evs).Error
	return evs, err
}

// LatestScheduleEvent returns the most recent scheduling entry for a deployment.
// `found` is false when the deployment has never been reported unschedulable.
// Callers use it to pace re-recording; for "how long has this been blocked",
// use FirstScheduleEvent - a rolling window of entries never ages past one
// window, so the latest entry cannot answer that.
func (s *Store) LatestScheduleEvent(deploymentID uint) (InstanceEvent, bool, error) {
	return s.scheduleEvent(deploymentID, "id desc")
}

// FirstScheduleEvent returns the earliest scheduling entry for a deployment -
// the moment it was first reported unschedulable.
func (s *Store) FirstScheduleEvent(deploymentID uint) (InstanceEvent, bool, error) {
	return s.scheduleEvent(deploymentID, "id asc")
}

func (s *Store) scheduleEvent(deploymentID uint, order string) (InstanceEvent, bool, error) {
	if deploymentID == 0 {
		return InstanceEvent{}, false, nil
	}
	var ev InstanceEvent
	err := s.db.Where("deployment_id = ? AND kind = ?", deploymentID, EventKindSchedule).
		Order(order).First(&ev).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return InstanceEvent{}, false, nil
	}
	return ev, err == nil, err
}
