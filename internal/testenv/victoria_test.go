package testenv

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func victoriaRequest(t *testing.T, method, endpoint, body string, want int) []byte {
	t.Helper()
	req, err := http.NewRequest(method, endpoint, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != want {
		t.Fatalf("%s: HTTP %d, want %d: %s", endpoint, resp.StatusCode, want, data)
	}
	return data
}

func TestVictoriaLogsHTTPAggregatesAndHits(t *testing.T) {
	vl := newTestVL(t)
	var body bytes.Buffer
	base := int64(1700000000000)
	base -= base % 1000
	for i := 0; i < 152; i++ {
		level := "info"
		if i%2 == 0 {
			level = "error"
		}
		ts := base + int64(i)*10
		if i == 150 {
			ts = base - 1
		}
		if i == 151 {
			ts = base + 3000
		}
		_ = json.NewEncoder(&body).Encode(map[string]string{"_time": time.UnixMilli(ts).UTC().Format(time.RFC3339Nano), "_msg": "CUDA out of memory", "level": level, "instance": "ctr-1", "node": "n1"})
	}
	victoriaRequest(t, "POST", vl+"/insert/jsonline", body.String(), 204)
	params := url.Values{"query": {`("CUDA out of memory") AND instance:"ctr-"* AND level:in("info","error")`}, "start": {time.UnixMilli(base).UTC().Format(time.RFC3339Nano)}, "end": {time.UnixMilli(base + 3000).UTC().Format(time.RFC3339Nano)}, "limit": {"2"}}
	params.Set("query", params.Get("query")+" | stats count() as total")
	data := victoriaRequest(t, "GET", vl+"/select/logsql/query?"+params.Encode(), "", 200)
	if !strings.Contains(string(data), `"total":"150"`) {
		t.Fatalf("aggregate truncated: %s", data)
	}
	params.Set("query", `* | stats by (level) count() as n`)
	data = victoriaRequest(t, "GET", vl+"/select/logsql/query?"+params.Encode(), "", 200)
	if strings.Count(string(data), `"n":"75"`) != 2 {
		t.Fatalf("groups: %s", data)
	}
	params.Set("query", `("CUDA" OR "missing") AND NOT "skip" AND node:"n1" AND level:in("error")`)
	params.Set("field", "level")
	params.Set("step", "1000ms")
	data = victoriaRequest(t, "GET", vl+"/select/logsql/hits?"+params.Encode(), "", 200)
	var result struct {
		Hits []struct {
			Fields     map[string]string
			Timestamps []string
			Values     []uint64
			Total      uint64
		}
	}
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Hits) != 1 {
		t.Fatalf("series: %s", data)
	}
	s := result.Hits[0]
	if s.Fields["level"] != "error" || fmt.Sprint(s.Values) != "[50 25 0]" || s.Total != 75 || len(s.Timestamps) != 3 || s.Timestamps[0] != time.UnixMilli(base).UTC().Format(time.RFC3339Nano) {
		t.Fatalf("hits wire: %s", data)
	}
	params.Set("query", `* | sort by (_time) asc | limit 2`)
	data = victoriaRequest(t, "GET", vl+"/select/logsql/query?"+params.Encode(), "", 200)
	if !strings.Contains(strings.Split(string(data), "\n")[0], time.UnixMilli(base).UTC().Format(time.RFC3339Nano)) {
		t.Fatalf("ascending context: %s", data)
	}
}

func TestVictoriaHTTPRejectsMalformedInput(t *testing.T) {
	vm, vl := StartVictoriaStores(t)
	for _, body := range []string{`{`, `{"metric":{"__name__":"m"},"timestamps":[1,2],"values":[1]}`} {
		victoriaRequest(t, "POST", vm+"/api/v1/import", body, 400)
	}
	for _, q := range []string{`"unterminated`, `* | unknown`, `("x" AND)`, `node:in("n",)`, `bogus:regex("x")`} {
		t.Run(q, func(t *testing.T) {
			victoriaRequest(t, "GET", vl+"/select/logsql/query?query="+url.QueryEscape(q), "", 400)
		})
	}
	for _, suffix := range []string{"&step=0ms", "&step=nonsense", "&step=1000ms&start=bad", "&step=1000ms&end=bad"} {
		victoriaRequest(t, "GET", vl+"/select/logsql/hits?query=*&field=level"+suffix, "", 400)
	}
}

func TestVictoriaLogsHitsSubsecondGridAndUnknownLevel(t *testing.T) {
	vl := newTestVL(t)
	base := int64(1700000000000)
	var body bytes.Buffer
	for _, offset := range []int64{100, 249, 250, 749, 750} {
		_ = json.NewEncoder(&body).Encode(map[string]string{"_time": time.UnixMilli(base + offset).UTC().Format(time.RFC3339Nano), "_msg": `say "hi" | done`})
	}
	victoriaRequest(t, "POST", vl+"/insert/jsonline", body.String(), 204)
	q := url.Values{"query": {`"say ""hi"" | done"`}, "start": {time.UnixMilli(base + 100).UTC().Format(time.RFC3339Nano)}, "end": {time.UnixMilli(base + 750).UTC().Format(time.RFC3339Nano)}, "field": {"level"}, "step": {"250ms"}}
	data := victoriaRequest(t, "GET", vl+"/select/logsql/hits?"+q.Encode(), "", 200)
	var result struct {
		Hits []vlHitsSeries `json:"hits"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Hits) != 1 || result.Hits[0].Fields["level"] != "" || fmt.Sprint(result.Hits[0].Values) != "[2 1 1]" || result.Hits[0].Total != 4 || result.Hits[0].Timestamps[0] != time.UnixMilli(base).UTC().Format(time.RFC3339Nano) {
		t.Fatalf("subsecond grid and exclusive end: %s", data)
	}
}

func TestVictoriaLogsHTTPWordPhraseAndPrefixSemantics(t *testing.T) {
	for _, tc := range []struct {
		name, query string
		messages    []string
		want        int
	}{
		{"word-case-suffix-midword", `"error"`, []string{"error", "an error happened", "ERROR", "errors", "fooerror", "error_suffix"}, 2},
		{"word-unicode-boundaries", `"error"`, []string{"error!", "éerror", "error字", "_error", "error_"}, 1},
		{"prefix-case-midword", `"ERR"*`, []string{"ERROR", "ERR: failed", "lowercaseerror", "error", "fooERROR"}, 2},
		{"phrase-exact-punctuation-boundaries", `"ssh: login fail"`, []string{"ERROR: ssh: login fail for user", "ssh: login fail!", "ssh: login failed", "SSH: login fail", "xssh: login fail", "ssh login fail"}, 2},
		{"phrase-prefix", `"unexpected fail"*`, []string{"unexpected fail: IO error", "error:unexpected failure", "unexpectedly failed", "xunexpected failure", "Unexpected failure"}, 2},
		{"field-word", `node:"n"`, []string{"n", "prefix n suffix", "N", "nn", "xn"}, 2},
		{"field-phrase-prefix", `node:"rack n"*`, []string{"rack node", "prefix rack n1", "rackname n1", "Rack n1"}, 2},
		{"field-in-exact", `node:in("n")`, []string{"n", "prefix n suffix", "N"}, 1},
		{"actual-keyword", `("CUDA out of memory") AND level:in("error")`, []string{"CUDA out of memory during batch", "CUDA out of memoryX", "cuda out of memory"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vl := newTestVL(t)
			var body bytes.Buffer
			for _, message := range tc.messages {
				_ = json.NewEncoder(&body).Encode(map[string]string{"_time": "2026-12-14T00:00:00Z", "_msg": message, "node": message, "level": "error"})
			}
			victoriaRequest(t, "POST", vl+"/insert/jsonline", body.String(), 204)
			data := victoriaRequest(t, "GET", vl+"/select/logsql/query?query="+url.QueryEscape(tc.query+" | stats count() as total"), "", 200)
			var count struct {
				Total string `json:"total"`
			}
			if err := json.Unmarshal(data, &count); err != nil {
				t.Fatal(err)
			}
			if count.Total != fmt.Sprint(tc.want) {
				t.Fatalf("query %s: got %s, want %d", tc.query, data, tc.want)
			}
		})
	}
	vl := newTestVL(t)
	victoriaRequest(t, "GET", vl+"/select/logsql/query?query="+url.QueryEscape(`i("error")`), "", 400)
}
