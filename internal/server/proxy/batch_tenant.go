package proxy

import (
	"bytes"
	"io"
	"net/http"
	"strconv"

	"aiseed.ai/aiseed/internal/server/uxrecord"
)

// checkBatchTenant is independent of API key lifetime and quota. An accepted
// batch can outlive the key used to create it, but can only run for an active
// tenant.
func (p *Proxy) checkBatchTenant(r *http.Request) *refusal {
	caller, ok := uxrecord.CallerFrom(r.Context())
	if !ok || caller.Source != uxrecord.SourceBatch {
		return nil
	}
	scope := keyScopeFrom(r.Context())
	if caller.TenantID == 0 || scope == nil || scope.TenantID != caller.TenantID {
		return refuse(ErrorUnauthorized, nil)
	}
	if p.store != nil {
		active, err := p.store.TenantActive(caller.TenantID)
		if err == nil {
			if !active {
				return refuse(ErrorTenantSuspended, nil)
			}
			return nil
		}
		p.log.Warn("batch tenant lookup failed", "tenant_id", caller.TenantID, "err", err)
	}
	return refuse(ErrorGatewayInternal, map[string]any{"detail": "could not check the batch tenant"})
}

// A batch can wait for a wake or be replayed after replica failure or
// preemption. Check again at each dispatch, before the transport can dial.
// Return a refusal as an HTTP response so a replica retry cannot bypass it.
type batchTenantTransport struct {
	proxy *Proxy
	base  http.RoundTripper
}

func (t batchTenantTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if rejection := t.proxy.checkBatchTenant(r); rejection != nil {
		if r.Body != nil {
			_ = r.Body.Close()
		}
		body := apiErrorBody(rejection.code, rejection.params, rejection.status())
		return &http.Response{
			StatusCode:    rejection.status(),
			Status:        strconv.Itoa(rejection.status()) + " " + http.StatusText(rejection.status()),
			Header:        http.Header{"Content-Type": {"application/json"}},
			Body:          io.NopCloser(bytes.NewReader(body)),
			ContentLength: int64(len(body)),
			Request:       r,
		}, nil
	}
	return t.base.RoundTrip(r)
}
