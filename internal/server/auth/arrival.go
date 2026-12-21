package auth

import (
	"context"
	"net/http"
)

type relayedPeerKey struct{}

// WithRelayedPeer records the actual socket peer for a client relayed by a
// trusted TCP entry. The declared client cannot acquire direct peer trust.
func WithRelayedPeer(ctx context.Context, peer string) context.Context {
	return context.WithValue(ctx, relayedPeerKey{}, peer)
}

// Relayed reports a non-LOCAL PROXY connection, even when it named no client.
func Relayed(r *http.Request) bool {
	_, ok := r.Context().Value(relayedPeerKey{}).(string)
	return ok
}

// SocketPeer returns the TCP peer, independently of the declared client.
func SocketPeer(r *http.Request) string {
	if peer, ok := r.Context().Value(relayedPeerKey{}).(string); ok {
		return peer
	}
	return r.RemoteAddr
}
