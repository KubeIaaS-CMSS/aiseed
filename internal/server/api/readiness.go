package api

import (
	"errors"
	"net/http"
)

// errBusinessNotReady is all a probe learns from a server that is not ready.
var errBusinessNotReady = errors.New("business service is not ready")

// errGatewayNotReady answers the gateway's own readiness question. It says
// nothing about which half is missing: a probe needs a yes or a no.
var errGatewayNotReady = errors.New("gateway is not ready")

// ready is anonymous but remains inside the App's ordinary business gates.
// A fixed response exposes no settings, identities, counts, or storage errors.
//
// ?function=gateway adds the gateway's own readiness to the business check.
// The bare /readyz still means what it always did - the management API is up
// and its database readable - which is the right question for a console, and
// the wrong one for the inference entrance: a server whose routing snapshot
// never loaded, or to which no node is connected, answers 200 while refusing
// every /v1 request. A probe in front of the gateway asks for the stricter
// answer instead.
//
// Neither condition covers sleeping deployments: a request for a sleeping one
// is held and wakes it, so "no instance is running" is not "cannot serve".
func (a *apiHandlers) ready(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if a.d.Store == nil || a.d.AuthSigner == nil || a.d.Store.CheckBusinessReads(r.Context()) != nil {
		writeErr(w, http.StatusServiceUnavailable, errBusinessNotReady)
		return
	}
	if r.URL.Query().Get("function") == "gateway" && !a.gatewayReady() {
		writeErr(w, http.StatusServiceUnavailable, errGatewayNotReady)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

// gatewayReady reports whether the gateway can serve at all: its routing
// snapshot has loaded, and at least one node's data plane is connected to
// carry the request to. Either source may be unwired (nil), and an unwired
// one is not evidence of a problem - only a wired one reporting no is.
func (a *apiHandlers) gatewayReady() bool {
	if a.d.GatewayStatus.RoutingReady != nil && !a.d.GatewayStatus.RoutingReady() {
		return false
	}
	if a.d.GatewayStatus.SessionCount != nil && a.d.GatewayStatus.SessionCount() == 0 {
		return false
	}
	return true
}
