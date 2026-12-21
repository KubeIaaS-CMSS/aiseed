package store

import (
	"cmp"
	"slices"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/pdmode"
	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/server/benchqueue"
)

// activeBenchmarkStates are the states of a run admitted and not yet
// finished: it holds its load origin, deployment and node.
var activeBenchmarkStates = []string{"pending", "running"}

// openBenchmarkStates are the states of a run not yet finished, queued ones
// included (ADR 0097).
var openBenchmarkStates = []string{"queued", "pending", "running"}

// BenchmarkRunOpen says whether a run in state is not finished yet: it can
// still be canceled and cannot be deleted.
func BenchmarkRunOpen(state string) bool { return slices.Contains(openBenchmarkStates, state) }

// ActiveBenchmarkRun is what deciding whether a run contends with a run not
// yet finished needs of it.
type ActiveBenchmarkRun struct {
	ID           uint
	Name         string
	State        string
	LoadOrigin   string
	TargetKind   string
	DeploymentID uint
	InstanceUUID string
	// TargetNodeID is the node hosting the run's managed target leader: the
	// instance the run pinned at creation, or, when that instance is gone or
	// none was pinned, the deployment's newest rank 0 instance. Zero for an
	// external target, a deployment with no such instance left, or a run
	// with no deployment.
	TargetNodeID uint
	CreatedAt    time.Time
}

// QueueRun is the run as the queue rule sees it: only a managed target names
// a deployment.
func (r ActiveBenchmarkRun) QueueRun() benchqueue.Run {
	out := benchqueue.Run{ID: r.ID, Name: r.Name, Queued: r.State == "queued", LoadOrigin: r.LoadOrigin, TargetNodeID: r.TargetNodeID}
	if r.TargetKind == "instance" {
		out.DeploymentID = r.DeploymentID
	}
	return out
}

// ActiveBenchmarkRuns lists the runs not yet finished, queued ones included,
// newest first, with the node each one's target runs on. It reads them over
// the state index and their instances in at most two batched reads, so its
// cost follows the number of open runs, never the history of finished ones.
func (s *Store) ActiveBenchmarkRuns() ([]ActiveBenchmarkRun, error) {
	return openBenchmarkRuns(s.reader())
}

// BenchmarkQueueView is where every queued run stands now and how long a run
// may wait, read once for a whole list (ADR 0097 decision 7): one read of the
// open runs, never of the finished ones.
type BenchmarkQueueView struct {
	queue   *benchqueue.Queue
	MaxWait time.Duration
}

// BenchmarkQueueView reads the queue as it stands now.
func (s *Store) BenchmarkQueueView() (BenchmarkQueueView, error) {
	runs, err := s.ActiveBenchmarkRuns()
	if err != nil {
		return BenchmarkQueueView{}, err
	}
	return BenchmarkQueueView{queue: benchqueue.Evaluate(queueRuns(runs)), MaxWait: s.BenchmarkQueuePolicy().MaxWait()}, nil
}

// Standing is where run id stands in the queue; false when it is not queued,
// or was not when the view was read.
func (v BenchmarkQueueView) Standing(id uint) (benchqueue.Standing, bool) {
	if v.queue == nil {
		return benchqueue.Standing{}, false
	}
	return v.queue.Standing(id)
}

func queueRuns(runs []ActiveBenchmarkRun) []benchqueue.Run {
	out := make([]benchqueue.Run, len(runs))
	for i, run := range runs {
		out[i] = run.QueueRun()
	}
	return out
}

// openBenchmarkRuns reads the open runs through db: the reader for a read
// model, the write transaction for a decision.
func openBenchmarkRuns(db *gorm.DB) ([]ActiveBenchmarkRun, error) {
	var rows []BenchmarkRun
	if err := openBenchmarkRunsQuery(db).Find(&rows).Error; err != nil {
		return nil, err
	}
	slices.SortFunc(rows, func(a, b BenchmarkRun) int { return cmp.Compare(b.ID, a.ID) })
	return resolveBenchmarkTargetNodes(db, rows)
}

// openBenchmarkRunsQuery reads the runs not yet finished over the state index,
// never the finished history. No ORDER BY: SQLite would rather walk the whole
// table by primary key than sort the few rows the index finds; the caller
// sorts them.
func openBenchmarkRunsQuery(db *gorm.DB) *gorm.DB {
	return db.Model(&BenchmarkRun{}).
		Select("id", "name", "state", "load_origin", "target_kind", "deployment_id", "instance_uuid", "created_at").
		Where("state IN ?", openBenchmarkStates)
}

// resolveBenchmarkTargetNodes pairs each run with the node its target runs on
// now, in at most two batched reads.
func resolveBenchmarkTargetNodes(db *gorm.DB, rows []BenchmarkRun) ([]ActiveBenchmarkRun, error) {
	out := make([]ActiveBenchmarkRun, len(rows))
	var pinned []string
	for i, run := range rows {
		out[i] = ActiveBenchmarkRun{ID: run.ID, Name: run.Name, State: run.State, LoadOrigin: run.LoadOrigin, TargetKind: run.TargetKind, DeploymentID: run.DeploymentID, InstanceUUID: run.InstanceUUID, CreatedAt: run.CreatedAt}
		if managedBenchmarkTarget(run) && run.LoadOrigin != "server" && run.InstanceUUID != "" {
			pinned = append(pinned, run.InstanceUUID)
		}
	}
	nodeOfInstance, err := instanceNodes(db, pinned)
	if err != nil {
		return nil, err
	}
	var leaderless []uint
	for i, run := range rows {
		if !managedBenchmarkTarget(run) {
			continue
		}
		if node, ok := nodeOfInstance[run.InstanceUUID]; ok && run.LoadOrigin != "server" {
			out[i].TargetNodeID = node
			continue
		}
		leaderless = append(leaderless, run.DeploymentID)
	}
	nodeOfLeader, err := deploymentLeaderNodes(db, leaderless)
	if err != nil {
		return nil, err
	}
	for i, run := range rows {
		if out[i].TargetNodeID == 0 && managedBenchmarkTarget(run) {
			out[i].TargetNodeID = nodeOfLeader[run.DeploymentID]
		}
	}
	return out, nil
}

// managedBenchmarkTarget reports whether run measures a deployment of this
// platform, whose instances run on a node.
func managedBenchmarkTarget(run BenchmarkRun) bool {
	return run.TargetKind == "instance" && run.DeploymentID != 0
}

// instanceNodes maps each named instance that still exists to its node.
func instanceNodes(db *gorm.DB, uuids []string) (map[string]uint, error) {
	out := map[string]uint{}
	if len(uuids) == 0 {
		return out, nil
	}
	var rows []Instance
	if err := db.Model(&Instance{}).Select("uuid", "node_id").
		Where("uuid IN ?", slices.Compact(slices.Sorted(slices.Values(uuids)))).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.UUID] = row.NodeID
	}
	return out, nil
}

// deploymentLeaderNodes maps each deployment to its current serving leader.
// Retained stopped or sleeping instances cannot describe gateway occupancy.
func deploymentLeaderNodes(db *gorm.DB, ids []uint) (map[uint]uint, error) {
	out := map[uint]uint{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []Instance
	if err := db.Model(&Instance{}).Select("id", "uuid", "deployment_id", "node_id", "node_rank", "state", "sleep_level", "spec", "headless", "api_port", "role").
		Where("deployment_id IN ? AND node_rank = 0", slices.Compact(slices.Sorted(slices.Values(ids)))).Find(&rows).Error; err != nil {
		return nil, err
	}
	newest := map[uint]*Instance{}
	for i := range rows {
		row := &rows[i]
		if !BenchmarkInstanceServes(row) {
			continue
		}
		if before := newest[row.DeploymentID]; before == nil || row.ID > before.ID {
			newest[row.DeploymentID] = row
			out[row.DeploymentID] = row.NodeID
		}
	}
	return out, nil
}

// BenchmarkInstanceServes is the serving eligibility shared by queue occupancy
// and the target snapshot: a rank-zero chat entry, awake and running.
func BenchmarkInstanceServes(in *Instance) bool {
	return in != nil && in.State == proto.InstRunning && !in.Asleep() && !in.Headless && in.APIPort > 0 && in.NodeRank == 0 && (in.Role == "" || in.Role == pdmode.RoleDecode)
}

// BenchmarkServingLeader chooses the newest serving instance consistently.
func BenchmarkServingLeader(instances []Instance) *Instance {
	var selected *Instance
	for i := range instances {
		in := &instances[i]
		if BenchmarkInstanceServes(in) && (selected == nil || in.ID > selected.ID) {
			selected = in
		}
	}
	return selected
}
