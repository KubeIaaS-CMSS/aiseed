package statsdb

import (
	"context"
	"database/sql"

	"aiseed.ai/aiseed/internal/server/rollup"
)

// schemaV5 adds the per-API-key service quality: the same figures as
// quality_hourly but keyed by API key instead of deployment/priority class,
// so a key's requests across every deployment can be answered from 24 rows a
// day rather than scanning the request log (ux.db keeps only seven days).
var schemaV5 = []string{
	`CREATE TABLE key_quality_hourly (
		hour_ms INTEGER NOT NULL, api_key_id INTEGER NOT NULL,
		requests INTEGER NOT NULL, completed INTEGER NOT NULL, length INTEGER NOT NULL,
		client_closed INTEGER NOT NULL, interrupted INTEGER NOT NULL, error INTEGER NOT NULL,
		ttft_hist BLOB NOT NULL, e2e_hist BLOB NOT NULL,
		output_tokens INTEGER NOT NULL, decode_ms INTEGER NOT NULL,
		PRIMARY KEY (hour_ms, api_key_id))`,
	`CREATE TABLE key_quality_daily (
		day INTEGER NOT NULL, api_key_id INTEGER NOT NULL,
		requests INTEGER NOT NULL, completed INTEGER NOT NULL, length INTEGER NOT NULL,
		client_closed INTEGER NOT NULL, interrupted INTEGER NOT NULL, error INTEGER NOT NULL,
		ttft_hist BLOB NOT NULL, e2e_hist BLOB NOT NULL,
		output_tokens INTEGER NOT NULL, decode_ms INTEGER NOT NULL,
		PRIMARY KEY (day, api_key_id))`,
}

// AddKeyQuality adds a per-key delta to the hour rows. Like AddQuality the
// histograms are merged in Go, since SQL cannot add two encodings.
func (s *Store) AddKeyQuality(ctx context.Context, delta map[rollup.KeyQualityKey]rollup.Quality) error {
	if len(delta) == 0 {
		return nil
	}
	return s.inTx(ctx, func(tx *sql.Tx) error { return addKeyQualityTx(ctx, tx, delta) })
}

// AddQualityWithKeyBackfill writes a request-log fill of both the deployment
// quality and the per-key quality in one transaction with the backfill state:
// a fill cut short resumes without either table counting a day twice.
func (s *Store) AddQualityWithKeyBackfill(ctx context.Context, quality map[rollup.QualityKey]rollup.Quality, keyQuality map[rollup.KeyQualityKey]rollup.Quality, b Backfill) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if err := addQualityTx(ctx, tx, quality); err != nil {
			return err
		}
		if err := addKeyQualityTx(ctx, tx, keyQuality); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO backfill (kind, through_ms, done) VALUES (?, ?, ?)
			ON CONFLICT (kind) DO UPDATE SET through_ms = excluded.through_ms, done = excluded.done`, string(KindQuality), b.ThroughMS, b.Done)
		return err
	})
}

func addKeyQualityTx(ctx context.Context, tx *sql.Tx, delta map[rollup.KeyQualityKey]rollup.Quality) error {
	read, err := tx.PrepareContext(ctx, `SELECT requests, completed, length, client_closed, interrupted, error,
		ttft_hist, e2e_hist, output_tokens, decode_ms FROM key_quality_hourly WHERE hour_ms = ? AND api_key_id = ?`)
	if err != nil {
		return err
	}
	defer read.Close()
	write, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO key_quality_hourly (hour_ms, api_key_id,
		requests, completed, length, client_closed, interrupted, error, ttft_hist, e2e_hist, output_tokens, decode_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer write.Close()
	for k, d := range delta {
		cur, err := scanQuality(read.QueryRowContext(ctx, k.HourMS, k.APIKeyID))
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		cur.Add(d)
		if _, err := write.ExecContext(ctx, append([]any{k.HourMS, k.APIKeyID}, qualityArgs(cur)...)...); err != nil {
			return err
		}
	}
	return nil
}

// keyQualityDayKey is a day row's API key.
type keyQualityDayKey struct{ apiKeyID uint }

func rollKeyQualityDay(ctx context.Context, tx *sql.Tx, from, to int64) (map[keyQualityDayKey]rollup.Quality, error) {
	rows, err := tx.QueryContext(ctx, `SELECT api_key_id, requests, completed, length, client_closed, interrupted, error,
		ttft_hist, e2e_hist, output_tokens, decode_ms FROM key_quality_hourly WHERE hour_ms >= ? AND hour_ms < ?`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[keyQualityDayKey]rollup.Quality{}
	for rows.Next() {
		var k keyQualityDayKey
		q, err := scanQuality(scanPrefixed{rows: rows, first: &k.apiKeyID})
		if err != nil {
			return nil, err
		}
		cur := out[k]
		cur.Add(q)
		out[k] = cur
	}
	return out, rows.Err()
}

// KeyQualityRow is one key's quality over a range: counts and the encoded
// histograms needed for a percentile.
type KeyQualityRow struct {
	APIKeyID uint
	rollup.Quality
}

// KeyQualityDays reads the rolled day rows in [fromDay, toDay), summed per
// key. The caller skips days that were not rolled up.
func (s *Store) KeyQualityDays(ctx context.Context, fromDay, toDay rollup.Day) ([]KeyQualityRow, error) {
	return s.keyQuality(ctx, `SELECT api_key_id, requests, completed, length, client_closed, interrupted, error,
		ttft_hist, e2e_hist, output_tokens, decode_ms FROM key_quality_daily
		WHERE day >= ? AND day < ?`, int32(fromDay), int32(toDay))
}

// KeyQualityHours reads the hour rows in [fromMS, toMS), summed per key.
func (s *Store) KeyQualityHours(ctx context.Context, fromMS, toMS int64) ([]KeyQualityRow, error) {
	return s.keyQuality(ctx, `SELECT api_key_id, requests, completed, length, client_closed, interrupted, error,
		ttft_hist, e2e_hist, output_tokens, decode_ms FROM key_quality_hourly
		WHERE hour_ms >= ? AND hour_ms < ?`, fromMS, toMS)
}

func (s *Store) keyQuality(ctx context.Context, query string, args ...any) ([]KeyQualityRow, error) {
	rows, err := s.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	acc := map[uint]*rollup.Quality{}
	for rows.Next() {
		var id uint
		q, err := scanQuality(scanPrefixed{rows: rows, first: &id})
		if err != nil {
			return nil, err
		}
		cur := acc[id]
		if cur == nil {
			cur = new(rollup.Quality)
			acc[id] = cur
		}
		cur.Add(q)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]KeyQualityRow, 0, len(acc))
	for id, q := range acc {
		out = append(out, KeyQualityRow{APIKeyID: id, Quality: *q})
	}
	return out, nil
}
