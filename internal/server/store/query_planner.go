package store

// OptimizeQueryPlanner lets SQLite refresh the statistics its planner reads
// (sqlite_stat1). Without them the planner works from built-in guesses, which
// is what makes the EXISTS/IN subqueries over deployments and the state
// filters over instances pick a plan by luck once a fleet is large enough.
//
// PRAGMA optimize is the incremental form: it analyzes only what the queries
// on this connection have made worth analyzing, and does nothing when nothing
// changed, so it is cheap enough to run beside a retention sweep. A database
// that has never been analyzed gets one bounded ANALYZE first, because
// optimize alone can decide there is nothing to do yet: analysis_limit samples
// an index instead of scanning it, which keeps a multi-hundred-megabyte events
// table to milliseconds.
//
// It runs on the write connection because ANALYZE writes sqlite_stat1; the
// planner of every connection then reads the same table.
func (s *Store) OptimizeQueryPlanner() error {
	analyzed, err := s.hasQueryPlannerStatistics()
	if err != nil {
		return err
	}
	if !analyzed {
		if err := s.db.Exec("PRAGMA analysis_limit=1000").Error; err != nil {
			return err
		}
		if err := s.db.Exec("ANALYZE").Error; err != nil {
			return err
		}
		if err := s.db.Exec("PRAGMA analysis_limit=0").Error; err != nil {
			return err
		}
	}
	return s.db.Exec("PRAGMA optimize").Error
}

// hasQueryPlannerStatistics reports whether ANALYZE has ever run: sqlite_stat1
// is the table it fills, and it does not exist until then.
func (s *Store) hasQueryPlannerStatistics() (bool, error) {
	var n int64
	err := s.db.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'sqlite_stat1'").Scan(&n).Error
	return n > 0, err
}
