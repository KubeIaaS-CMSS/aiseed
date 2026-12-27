package store

func terminalBenchmarkState(s string) bool {
	return s == "done" || s == "failed" || s == "canceled"
}

func validBenchmarkTransition(from, to string) bool {
	if to == "" {
		return false
	}
	if from == "queued" {
		// Admission, cancellation, the wait limit and a vanished target
		// (ADR 0097); executor reports never move a queued run, see
		// ApplyBenchmarkStatus.
		return to == "pending" || to == "failed" || to == "canceled"
	}
	if from == "" || from == "pending" {
		return to == "pending" || to == "running" || terminalBenchmarkState(to)
	}
	if from == "running" {
		return to == "running" || terminalBenchmarkState(to)
	}
	return false
}
