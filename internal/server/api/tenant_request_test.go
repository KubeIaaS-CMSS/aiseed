package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"

	"aiseed.ai/aiseed/internal/server/auth"
)

// tenantHTTPRequest is for direct handler tests that intentionally bypass the
// Router middleware. Production requests receive the same principal from
// tenantContext before reaching a handler.
func tenantHTTPRequest(method, target string, body io.Reader) *http.Request {
	req := httptest.NewRequest(method, target, body)
	return req.WithContext(tenantTestContext(req.Context()))
}

func tenantTestContext(ctx context.Context) context.Context {
	return auth.WithPrincipal(ctx, auth.Principal{TenantID: 1})
}
