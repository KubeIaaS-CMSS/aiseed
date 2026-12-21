package testenv

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

func vlServeRead(w http.ResponseWriter, r *http.Request, stored []map[string]string) error {
	parts, err := vlSplitPipes(r.URL.Query().Get("query"))
	if err != nil {
		return err
	}
	pred, err := vlParse(parts[0])
	if err != nil {
		return err
	}
	var start, end int64
	for key, dst := range map[string]*int64{"start": &start, "end": &end} {
		if s := r.URL.Query().Get(key); s != "" {
			ts, err := time.Parse(time.RFC3339Nano, s)
			if err != nil {
				return fmt.Errorf("invalid %s: %w", key, err)
			}
			*dst = ts.UnixMilli()
		}
	}
	if end != 0 && start > end {
		return fmt.Errorf("start exceeds end")
	}
	var matching []map[string]string
	for _, row := range stored {
		ts := vlTestRowTime(row)
		if pred(row) && (start == 0 || ts >= start) && (end == 0 || ts < end) {
			matching = append(matching, row)
		}
	}
	if r.URL.Path == "/select/logsql/hits" {
		if len(parts) != 1 {
			return fmt.Errorf("hits pipes unsupported")
		}
		return vlServeHits(w, r, matching, start, end)
	}
	limit := 100
	if s := r.URL.Query().Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n <= 0 {
			return fmt.Errorf("invalid limit")
		}
		limit = n
	}
	ascending := false
	var output []map[string]string
	for i := 1; i < len(parts); i++ {
		pipe := parts[i]
		switch {
		case pipe == "stats count ( ) as total" && len(parts) == 2:
			output = []map[string]string{{"total": strconv.Itoa(len(matching))}}
		case strings.HasPrefix(pipe, "stats by ( ") && strings.HasSuffix(pipe, " ) count ( ) as n") && len(parts) == 2:
			by := strings.TrimSuffix(strings.TrimPrefix(pipe, "stats by ( "), " ) count ( ) as n")
			switch by {
			case "instance", "node", "source", "level":
			default:
				return fmt.Errorf("unsupported group %q", by)
			}
			output = vlGroupRows(matching, by)
		case pipe == "sort by ( _time ) asc" && i == 1:
			ascending = true
		case strings.HasPrefix(pipe, "limit ") && ascending && i == 2 && len(parts) == 3:
			n, err := strconv.Atoi(strings.TrimPrefix(pipe, "limit "))
			if err != nil || n <= 0 {
				return fmt.Errorf("invalid pipe limit")
			}
			if n < limit {
				limit = n
			}
		default:
			return fmt.Errorf("unsupported pipe %q", pipe)
		}
	}
	if output == nil {
		sort.SliceStable(matching, func(i, j int) bool {
			if ascending {
				return vlTestRowTime(matching[i]) < vlTestRowTime(matching[j])
			}
			return vlTestRowTime(matching[i]) > vlTestRowTime(matching[j])
		})
		if len(matching) > limit {
			matching = matching[:limit]
		}
		output = matching
	}
	w.Header().Set("Content-Type", "application/stream+json")
	for _, row := range output {
		if err := json.NewEncoder(w).Encode(row); err != nil {
			return err
		}
	}
	return nil
}

type vlHitsSeries struct {
	Fields     map[string]string `json:"fields"`
	Timestamps []string          `json:"timestamps"`
	Values     []uint64          `json:"values"`
	Total      uint64            `json:"total"`
}

func vlServeHits(w http.ResponseWriter, r *http.Request, rows []map[string]string, start, end int64) error {
	if r.URL.Query().Get("field") != "level" {
		return fmt.Errorf("hits requires field=level")
	}
	step, err := time.ParseDuration(r.URL.Query().Get("step"))
	if err != nil || step < time.Millisecond || step%time.Millisecond != 0 {
		return fmt.Errorf("invalid step")
	}
	ms := step.Milliseconds()
	// Missing bounds cover the observed rows, keeping unbounded sampler reads
	// finite while preserving the same epoch-aligned grid as explicit ranges.
	if start == 0 {
		for _, row := range rows {
			ts := vlTestRowTime(row)
			if start == 0 || ts < start {
				start = ts
			}
		}
	}
	if end == 0 {
		for _, row := range rows {
			ts := vlTestRowTime(row) + 1
			if ts > end {
				end = ts
			}
		}
	}
	first := start - start%ms
	last := end - 1
	if last >= first && (last-first)/ms > 1000000 {
		return fmt.Errorf("too many hits buckets")
	}
	series := map[string]*vlHitsSeries{}
	for _, row := range rows {
		level := row["level"]
		s := series[level]
		if s == nil {
			s = &vlHitsSeries{Fields: map[string]string{"level": level}}
			for ts := first; ts <= last; ts += ms {
				s.Timestamps = append(s.Timestamps, time.UnixMilli(ts).UTC().Format(time.RFC3339Nano))
				s.Values = append(s.Values, 0)
			}
			series[level] = s
		}
		index := (vlTestRowTime(row) - first) / ms
		s.Values[index]++
		s.Total++
	}
	keys := make([]string, 0, len(series))
	for key := range series {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := struct {
		Hits []*vlHitsSeries `json:"hits"`
	}{Hits: []*vlHitsSeries{}}
	for _, key := range keys {
		out.Hits = append(out.Hits, series[key])
	}
	w.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(w).Encode(out)
}
