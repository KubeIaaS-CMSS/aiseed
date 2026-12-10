package uxstore

import (
	"context"
	"database/sql"
	"fmt"
)

// RejectionCountsByKey tallies sampled rejection detail rows per API key
// over [fromMS, toMS]. Keys with zero rejections are absent. Rejections
// whose api_key_id is zero (authentication failures on an unrecognised
// key) are reported under key 0 so the caller can surface them as
// "unidentified".
func (s *Store) RejectionCountsByKey(ctx context.Context, fromMS, toMS int64) (map[uint]int64, error) {
	out := map[uint]int64{}
	err := s.eachDay(ctx, fromMS, toMS,
		func(day string) (string, []any) {
			return fmt.Sprintf(`SELECT api_key_id, SUM(weight) FROM %s WHERE ts >= ? AND ts <= ? GROUP BY api_key_id`, rejPrefix+day),
				[]any{fromMS, toMS}
		},
		func(rows *sql.Rows) error {
			var keyID uint
			var total int64
			if err := rows.Scan(&keyID, &total); err != nil {
				return err
			}
			out[keyID] += total
			return nil
		},
	)
	if err != nil {
		return nil, fmt.Errorf("uxstore: rejection counts by key: %w", err)
	}
	return out, nil
}
