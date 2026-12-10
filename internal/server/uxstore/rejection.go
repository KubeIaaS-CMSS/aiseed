package uxstore

import "aiseed.ai/aiseed/internal/server/uxrecord"

// rejectionCountKey groups every pre-routing refusal by its write bucket,
// stage and stable code. Unlike the request tables it carries no deployment
// identity: a refusal by definition has no selected target.
type rejectionCountKey struct {
	bucket int64
	stage  uxrecord.RejectionStage
	code   string
}

// rejectionSampler is the detail-row budget for rejections. It is simpler
// than the request sampler because every rejection is already anomalous:
// first budget rows are kept at weight 1, then every stride-th row is kept
// with weight stride. Sampling affects detail rows only; rows lost before the
// writer are not present in the count tables.
type rejectionSampler struct {
	budget int

	second    int64
	seen      int
	stride    int32
	skipped   int32
	strideRow int
}

func (s *rejectionSampler) keep(r uxrecord.Rejection, unixSecond int64) (bool, int32) {
	if unixSecond != s.second {
		*s = rejectionSampler{budget: s.budget, second: unixSecond, stride: 2}
	}
	s.seen++
	if s.seen <= s.budget {
		return true, 1
	}
	s.skipped++
	if s.skipped < s.stride {
		return false, 0
	}
	w := s.stride
	s.skipped = 0
	s.strideRow++
	if s.strideRow >= s.budget && s.stride < 1<<30 {
		s.stride *= 2
		s.strideRow = 0
	}
	return true, w
}
