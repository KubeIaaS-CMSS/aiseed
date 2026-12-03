package tsdb

import "testing"

// TestSQLiteStoreContract runs the shared contract (contract.go) against the
// SQLite store: the reference implementation every other Store is compared
// to (ADR 0085 decision 4). The VictoriaMetrics adapter runs the same cases
// in tsdbvm's own test, so a divergence is a failing assertion on both
// sides rather than a difference nobody wrote down.
func TestSQLiteStoreContract(t *testing.T) {
	// base 0: an embedded store has no retention floor, so the contract's
	// small offsets stay at the epoch — readable, and identical to where the
	// cases were first written.
	RunContractCases(t, 0, func(t *testing.T) Store {
		return openTemp(t)
	})
}
