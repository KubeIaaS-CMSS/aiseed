package app

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/agent/conn"
	"aiseed.ai/aiseed/internal/proto"
)

func TestReenrollAfterRejectGivesAFreshTokenOnlyForAnUnknownOne(t *testing.T) {
	calls := 0
	next := "fresh"
	var nextErr error
	a := &Agent{log: slog.New(slog.DiscardHandler), cfg: Config{Reenroll: func(context.Context) (string, error) { calls++; return next, nextErr }}}
	badToken := &conn.RejectError{Reason: "bad_token"}
	if token, ok := a.reenrollAfterReject(context.Background(), badToken, "old"); !ok || token != "fresh" {
		t.Fatalf("an unknown token = %q, %v", token, ok)
	}
	// Any other rejection is not about the token: no enrollment is asked.
	before := calls
	for _, reason := range []string{"proto_mismatch", "stale_session", ""} {
		if _, ok := a.reenrollAfterReject(context.Background(), &conn.RejectError{Reason: reason}, "old"); ok {
			t.Fatalf("a %q rejection re-enrolled", reason)
		}
	}
	if calls != before {
		t.Fatalf("enrollment was asked %d time(s) for rejections that are not about the token", calls-before)
	}
	// The same token again means the server will reject it again: wait instead of looping.
	next = "old"
	if _, ok := a.reenrollAfterReject(context.Background(), badToken, "old"); ok {
		t.Fatal("the rejected token was used again at once")
	}
	next, nextErr = "", errors.New("the server refused this node's enrollment")
	if _, ok := a.reenrollAfterReject(context.Background(), badToken, "old"); ok {
		t.Fatal("a failed enrollment gave a token")
	}
	// An agent that holds a node token of its own has nothing to enroll.
	plain := &Agent{log: slog.New(slog.DiscardHandler)}
	if _, ok := plain.reenrollAfterReject(context.Background(), badToken, "old"); ok {
		t.Fatal("an agent without an enrollment re-enrolled")
	}
}

// An agent whose node was deleted, and that holds no enrollment to trade for a
// token of its own, asks the server again at a growing interval instead of
// filing a rejection every five minutes for the life of the host.
func TestUnknownTokenBacksOffInsteadOfAskingForever(t *testing.T) {
	badToken := &conn.RejectError{Reason: proto.RejectBadToken}
	wait := newBackoff(5*time.Minute, 6*time.Hour)
	for i, want := range []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 40 * time.Minute} {
		if got := unknownTokenWait(badToken, false, wait); got != want {
			t.Fatalf("wait %d = %v, want %v", i+1, got, want)
		}
	}
	// It keeps doubling to the cap and then holds it.
	for i := 0; i < 20; i++ {
		wait.next()
	}
	if got := unknownTokenWait(badToken, false, wait); got != 6*time.Hour {
		t.Fatalf("wait at the cap = %v, want %v", got, 6*time.Hour)
	}
	// An agent that can enroll renews its token instead: the caller keeps its
	// five-minute pace, so nothing is backed off here.
	if got := unknownTokenWait(badToken, true, newBackoff(5*time.Minute, 6*time.Hour)); got != 0 {
		t.Fatalf("an agent that can enroll waited %v", got)
	}
	// Any other rejection is not about the token.
	for _, reason := range []string{proto.RejectProtoMismatch, proto.RejectStaleSession, ""} {
		if got := unknownTokenWait(&conn.RejectError{Reason: reason}, false, newBackoff(5*time.Minute, 6*time.Hour)); got != 0 {
			t.Fatalf("a %q rejection waited %v", reason, got)
		}
	}
}
