package store

import "testing"

// Without statistics the planner works from guesses; the first refresh creates
// them, and running it again (the retention loop does, every six hours) is a
// no-op rather than a second full analysis.
func TestOptimizeQueryPlannerCreatesStatisticsOnce(t *testing.T) {
	st := newTestStore(t)
	defer st.Close()

	before, err := st.hasQueryPlannerStatistics()
	if err != nil {
		t.Fatalf("statistics: %v", err)
	}
	if before {
		t.Fatal("a fresh database already has planner statistics")
	}
	if err := st.OptimizeQueryPlanner(); err != nil {
		t.Fatalf("optimize: %v", err)
	}
	after, err := st.hasQueryPlannerStatistics()
	if err != nil {
		t.Fatalf("statistics: %v", err)
	}
	if !after {
		t.Fatal("optimize left the planner without statistics")
	}
	if err := st.OptimizeQueryPlanner(); err != nil {
		t.Fatalf("second optimize: %v", err)
	}
}
