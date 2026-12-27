package aihelper

import "net/http"

// NewInternalClient speaks the chat protocol only through the supplied
// in-process deployment transport. There is no address or credential input.
func NewInternalClient(served string, gateway http.RoundTripper) (*Client, error) {
	if gateway == nil || served == "" {
		return nil, ErrInferenceServiceUnavailable
	}
	client := NewClientWithTransport(Endpoint{BaseURL: "http://aiseed.internal/v1", Model: served}, gateway)
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.http.CheckRedirect = noRedirect
	client.stream.CheckRedirect = noRedirect
	return client, nil
}
