package uxstore

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"aiseed.ai/aiseed/internal/server/tracecontext"
	"aiseed.ai/aiseed/internal/server/uxrecord"
)

// Lookup bounds. The window bound is uxrecord.MaxLookupWindow, shared with
// the monitor API that chooses windows.
const (
	// DefaultLookupLimit and MaxLookupLimit bound the requests returned; a
	// trace can hold many requests (an agent's run is one trace).
	DefaultLookupLimit = 100
	MaxLookupLimit     = 500
)

// LookupQuery finds requests by an identifier the caller holds, across
// deployments: a trace id (every request of the trace) or a request id.
// Exactly one of the two is set.
type LookupQuery struct {
	TraceID   tracecontext.TraceID
	RequestID string
	// FromMS and ToMS bound ReceivedMS, inclusive; both are required and
	// at most uxrecord.MaxLookupWindow apart.
	FromMS, ToMS int64
	// Limit <= 0 is DefaultLookupLimit, capped at MaxLookupLimit.
	Limit int
	// DeploymentIDs and APIKeyIDs are optional caller-provided scope filters.
	// A nil slice keeps the historical unscoped store contract; a non-nil empty
	// slice deliberately matches nothing. The app adapter always supplies the
	// active tenant's sets for monitor lookups.
	DeploymentIDs []uint
	APIKeyIDs     []uint
}

// Lookup returns the requests matching q, newest first. Neither id has an
// index of its own (an index on a random key makes every insert dirty a page
// of its own; see partitionDDL): each day's query lists the deployments with
// traffic in the window from that day's count table (every request is
// counted there, sampled out of the log or not) and walks the
// (deployment_id, ts, seq) index over the window for each of them, checking
// the id on the rows it reaches. A request the log sampled away is not
// found; its counts are still in the distributions.
func (s *Store) Lookup(ctx context.Context, q LookupQuery) ([]uxrecord.Request, error) {
	hasTrace, hasID := !q.TraceID.IsZero(), strings.TrimSpace(q.RequestID) != ""
	switch {
	case hasTrace == hasID:
		return nil, fmt.Errorf("%w: give a trace id or a request id", ErrBadQuery)
	case q.FromMS <= 0 || q.ToMS < q.FromMS:
		return nil, fmt.Errorf("%w: lookup needs a time window", ErrBadQuery)
	case q.ToMS-q.FromMS > uxrecord.MaxLookupWindow.Milliseconds():
		return nil, fmt.Errorf("%w: lookup window is longer than %s", ErrBadQuery, uxrecord.MaxLookupWindow)
	}
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultLookupLimit
	}
	limit = min(limit, MaxLookupLimit)
	if q.DeploymentIDs != nil && len(q.DeploymentIDs) == 0 {
		return []uxrecord.Request{}, nil
	}
	match, value := "r.trace_id = ?", any(q.TraceID[:])
	if hasID {
		match, value = "r.id = ?", strings.TrimSpace(q.RequestID)
	}
	var out []uxrecord.Request
	// Partitions are days of ReceivedMS read newest first, so each day's
	// newest-first rows continue the order of the day before.
	err := s.eachDay(ctx, q.FromMS, q.ToMS, func(day string) (string, []any) {
		query, args := lookupSQL(day, match, q.FromMS, q.ToMS, q.DeploymentIDs, value, limit-len(out))
		return query, args
	}, func(rows *sql.Rows) error {
		var seq int64
		r, err := scanRequest(rows, &seq)
		if err != nil {
			return err
		}
		out = append(out, r)
		return nil
	})
	return out, err
}

// LookupRejections returns the sampled pre-routing refusals matching a
// request id, newest first. A trace id is deliberately invalid here: a
// rejection happens before the gateway has enough of the request to settle
// its trace identity.
func (s *Store) LookupRejections(ctx context.Context, q LookupQuery) ([]uxrecord.Rejection, error) {
	if !q.TraceID.IsZero() {
		return nil, fmt.Errorf("%w: rejection lookup needs a request id", ErrBadQuery)
	}
	if strings.TrimSpace(q.RequestID) == "" {
		return nil, fmt.Errorf("%w: rejection lookup needs a request id", ErrBadQuery)
	}
	if q.FromMS <= 0 || q.ToMS < q.FromMS {
		return nil, fmt.Errorf("%w: lookup needs a time window", ErrBadQuery)
	}
	if q.ToMS-q.FromMS > uxrecord.MaxLookupWindow.Milliseconds() {
		return nil, fmt.Errorf("%w: lookup window is longer than %s", ErrBadQuery, uxrecord.MaxLookupWindow)
	}
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultLookupLimit
	}
	limit = min(limit, MaxLookupLimit)
	if q.APIKeyIDs != nil && len(q.APIKeyIDs) == 0 {
		return []uxrecord.Rejection{}, nil
	}
	id := strings.TrimSpace(q.RequestID)
	var out []uxrecord.Rejection
	err := s.eachDay(ctx, q.FromMS, q.ToMS, func(day string) (string, []any) {
		where := "id = ? AND ts >= ? AND ts <= ?"
		args := []any{id, q.FromMS, q.ToMS}
		if q.APIKeyIDs != nil {
			where += " AND api_key_id IN (" + placeholders(len(q.APIKeyIDs)) + ")"
			for _, keyID := range q.APIKeyIDs {
				args = append(args, int64(keyID))
			}
		}
		args = append(args, limit-len(out))
		return fmt.Sprintf(`SELECT id, ts, stage, code, status, api_key_id, user_id, source, path, weight
			FROM %s WHERE %s ORDER BY ts DESC, seq DESC LIMIT ?`, rejPrefix+day, where), args
	}, func(rows *sql.Rows) error {
		var r uxrecord.Rejection
		var stage string
		var source int
		if err := rows.Scan(&r.ID, &r.ReceivedMS, &stage, &r.Code, &r.Status, &r.APIKeyID,
			&r.UserID, &source, &r.Path, &r.Weight); err != nil {
			return err
		}
		parsed, ok := parseRejectionStage(stage)
		if !ok {
			return fmt.Errorf("%w: unknown rejection stage %q", ErrBadQuery, stage)
		}
		r.Stage, r.Source = parsed, uxrecord.Source(source)
		out = append(out, r)
		return nil
	})
	return out, err
}

func parseRejectionStage(stage string) (uxrecord.RejectionStage, bool) {
	switch stage {
	case uxrecord.RejectionAuthentication.String():
		return uxrecord.RejectionAuthentication, true
	case uxrecord.RejectionPriority.String():
		return uxrecord.RejectionPriority, true
	case uxrecord.RejectionRequestInput.String():
		return uxrecord.RejectionRequestInput, true
	case uxrecord.RejectionRouting.String():
		return uxrecord.RejectionRouting, true
	case uxrecord.RejectionAdmission.String():
		return uxrecord.RejectionAdmission, true
	}
	return 0, false
}

// lookupSQL is one day's lookup: the deployments counted in the window, then
// the _dep index walk of each over the window. The ORDER BY sorts only the
// matching rows.
func lookupSQL(day, match string, fromMS, toMS int64, deploymentIDs []uint, matchValue any, limit int) (string, []any) {
	where := "r.deployment_id IN (SELECT DISTINCT c.deployment_id FROM " + cntPrefix + day + " c WHERE c.bucket_ms >= ? AND c.bucket_ms <= ?)" +
		" AND r.ts >= ? AND r.ts <= ? AND " + match
	args := []any{floorBucket(fromMS), toMS, fromMS, toMS, matchValue}
	if deploymentIDs != nil {
		if len(deploymentIDs) == 1 {
			where += " AND r.deployment_id = ?"
			args = append(args, int64(deploymentIDs[0]))
		} else {
			where += " AND r.deployment_id IN (" + placeholders(len(deploymentIDs)) + ")"
			for _, id := range deploymentIDs {
				args = append(args, int64(id))
			}
		}
	}
	args = append(args, int64(limit))
	return fmt.Sprintf(`SELECT %s FROM %s r WHERE %s ORDER BY r.ts DESC, r.seq DESC LIMIT ?`, reqColumns, reqPrefix+day, where), args
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}
