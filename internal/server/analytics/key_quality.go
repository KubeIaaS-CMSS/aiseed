package analytics

import (
	"context"
	"time"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/rollup"
	"aiseed.ai/aiseed/internal/server/statsdb"
	"aiseed.ai/aiseed/internal/server/store"
)

// KeyQuality is each API key's request count, errors and TTFT p95 over the
// same seven days (today plus the six before it, in the statistics zone) as
// KeyUsage, so the two tables can be read side by side.
//
// The stitching mirrors KeyUsage: rolled days from the day table, hours for
// days whose roll did not run (the server was down at midnight) and for
// today. A key with no rows in the range is absent, which the client shows
// as a dash rather than a zero.
func (s *Service) KeyQuality(ctx context.Context) (dto.KeyQualityList, error) {
	return dto.KeyQualityList{}, store.ErrTenantContextRequired
}

func (s *Service) KeyQualityForTenant(ctx context.Context, tenantID uint) (dto.KeyQualityList, error) {
	if tenantID == 0 {
		return dto.KeyQualityList{}, store.ErrTenantContextRequired
	}
	loc, err := s.Retention().Location()
	if err != nil {
		loc = time.UTC
	}
	now := s.now()
	today := rollup.DayOf(now, loc)
	weekStart := rollup.DayOf(now.AddDate(0, 0, -6), loc)
	todayFrom, todayTo := today.HoursOf(loc)
	acc := map[uint]*rollup.Quality{}
	add := func(rows []statsdb.KeyQualityRow) {
		for _, r := range rows {
			cur := acc[r.APIKeyID]
			if cur == nil {
				cur = new(rollup.Quality)
				acc[r.APIKeyID] = cur
			}
			cur.Add(r.Quality)
		}
	}

	// Whole days that have been rolled up.
	rolled, err := s.Store.UsageRolledDays(ctx, int32(weekStart), int32(today))
	if err != nil {
		return dto.KeyQualityList{}, err
	}
	for d := weekStart; d < today; d = d.Next() {
		if !rolled[int32(d)] {
			continue
		}
		rows, err := s.Stats.KeyQualityDays(ctx, d, d.Next())
		if err != nil {
			return dto.KeyQualityList{}, err
		}
		add(rows)
	}
	// Hours of the days not rolled up, plus today (up to now).
	for d := weekStart; d <= today; d = d.Next() {
		if d < today && rolled[int32(d)] {
			continue
		}
		from, to := d.HoursOf(loc)
		if d == today {
			from, to = todayFrom, min(todayTo, now.UnixMilli())
		}
		if from >= to {
			continue
		}
		rows, err := s.Stats.KeyQualityHours(ctx, from, to)
		if err != nil {
			return dto.KeyQualityList{}, err
		}
		add(rows)
	}

	keys, err := s.Store.ListAPIKeysForTenant(tenantID)
	if err != nil {
		return dto.KeyQualityList{}, err
	}

	// Pre-routing rejections over the same 7-day window, by API key ID.
	// UXStore may be nil on servers without the request log.
	var rejCounts map[uint]int64
	if s.UXStore != nil {
		weekStartMS, _ := weekStart.Bounds(loc)
		_, weekEnd := today.Bounds(loc)
		rejCounts, err = s.UXStore.RejectionCountsByKey(ctx, weekStartMS, weekEnd)
		if err != nil {
			return dto.KeyQualityList{}, err
		}
	}

	out := dto.KeyQualityList{Items: []dto.KeyQuality{}, TimeZone: s.Retention().TimeZone}
	for _, k := range keys {
		q := acc[k.ID]
		if q == nil {
			continue
		}
		item := dto.KeyQuality{Prefix: k.Prefix, Requests: q.Requests, Error: q.Error, Rejections: rejCounts[k.ID]}
		if v, ok := q.TTFT.Quantile(0.95); ok {
			item.TTFTP95MS = ptr(v)
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}
