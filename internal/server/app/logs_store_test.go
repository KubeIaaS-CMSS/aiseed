package app

import (
	"bufio"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// startTestVL is the log-side counterpart of startTestVM (ADR 0086): a
// lightweight VictoriaLogs stand-in so assembly tests can start with the
// one log store configured. It keeps inserted jsonline rows in memory and
// answers queries with them, so tests can assert a batch actually reached
// the store without standing up a container.
func startTestVL(t *testing.T) string {
	t.Helper()
	var mu sync.Mutex
	var rows []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/insert/jsonline":
			body := r.Body
			if r.Header.Get("Content-Encoding") == "gzip" {
				zr, err := gzip.NewReader(body)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				defer zr.Close()
				body = zr
			}
			var incoming []string
			sc := bufio.NewScanner(body)
			sc.Buffer(make([]byte, 64*1024), 1024*1024)
			for sc.Scan() {
				if line := strings.TrimSpace(sc.Text()); line != "" {
					incoming = append(incoming, line)
				}
			}
			if err := sc.Err(); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			rows = append(rows, incoming...)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case "/select/logsql/query":
			mu.Lock()
			snapshot := append([]string(nil), rows...)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/stream+json")
			for _, line := range snapshot {
				_, _ = io.WriteString(w, line+"\n")
			}
		default:
			w.Header().Set("Content-Type", "application/json")
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}
