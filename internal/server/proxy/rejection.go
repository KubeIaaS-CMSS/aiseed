package proxy

import (
	"net/http"
	"time"

	"aiseed.ai/aiseed/internal/server/uxrecord"
)

// recordRejection observes a public /v1 refusal without changing the answer.
// Internal entry points are deliberately ignored, and an absent sink keeps
// tests and older callers on exactly the previous behavior.
func (p *Proxy) recordRejection(r *http.Request, stage uxrecord.RejectionStage, code string) {
	if p == nil || p.rejectionSink == nil || !publicV1Entry(r.Context()) {
		return
	}
	out := uxrecord.Rejection{
		ID:         requestID(r),
		ReceivedMS: time.Now().UnixMilli(),
		Path:       r.URL.Path,
		Stage:      stage,
		Code:       code,
		Status:     gatewayErrors[code].status,
		Source:     uxrecord.SourceAPI,
	}
	if caller, ok := uxrecord.CallerFrom(r.Context()); ok {
		out.Source, out.APIKeyID, out.UserID = caller.Source, caller.APIKeyID, caller.UserID
		if caller.ReceivedMS > 0 {
			out.ReceivedMS = caller.ReceivedMS
		}
	}
	p.rejectionSink(out)
}
