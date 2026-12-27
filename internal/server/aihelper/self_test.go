package aihelper

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type internalChatFunc func(*http.Request) (*http.Response, error)

func (f internalChatFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNewInternalClientRequiresGatewayAndRefusesRedirects(t *testing.T) {
	if _, err := NewInternalClient("chat", nil); !errors.Is(err, ErrInferenceServiceUnavailable) {
		t.Fatal(err)
	}
	calls := 0
	gateway := internalChatFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		var body ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if r.URL.Path != "/v1/chat/completions" || body.Model != "chat" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("unexpected internal request: %v %s", r.URL, body.Model)
		}
		return &http.Response{StatusCode: http.StatusTemporaryRedirect, Header: http.Header{"Location": {"https://example.invalid/other"}}, Body: io.NopCloser(strings.NewReader("redirect")), Request: r}, nil
	})
	client, err := NewInternalClient("chat", gateway)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := client.Chat(context.Background(), nil, nil); err == nil {
		t.Fatal("accepted redirect")
	}
	if _, _, err := client.ChatStream(context.Background(), nil, nil, nil, nil); err == nil {
		t.Fatal("accepted stream redirect")
	}
	if calls != 2 {
		t.Fatalf("redirect followed: %d calls", calls)
	}
}
