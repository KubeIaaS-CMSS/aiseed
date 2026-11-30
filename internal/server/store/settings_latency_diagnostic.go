package store

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

// logSettingWriteDiagnostic records the target return before the synchronous
// notification call can wait. Successful fast returns are checkpoints too;
// neither phase asserts delivery, and a transaction error does not establish
// COMMIT or ROLLBACK outcome.
func (s *Store) logSettingWriteDiagnostic(ctx context.Context, phase string, started time.Time, err error) {
	if ctx == nil {
		ctx = context.Background() // Only diagnostic context; never replace work's context.
	}
	log := s.diagnosticLogger
	if log == nil {
		log = slog.Default()
	}
	if !log.Enabled(ctx, slog.LevelDebug) {
		return
	}
	log.LogAttrs(ctx, slog.LevelDebug, "setting write diagnostic",
		slog.String("operation", "setting_write"), slog.String("phase", phase),
		slog.Int64("elapsed_ms", time.Since(started).Milliseconds()),
		slog.String("err_class", errorClass(err)),
		slog.String("caller_context_class", errorClass(ctx.Err())))
}

// errorClass names a failure without quoting the error text.
func errorClass(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	default:
		return "error"
	}
}
