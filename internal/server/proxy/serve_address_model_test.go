package proxy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/server/store"
)

func TestOwnAddressBindsModelBeforeEngineAliasRewrite(t *testing.T) {
	for _, alias := range []string{"", "omni", "internal-model"} {
		for _, encoding := range []string{"json", "multipart"} {
			for _, bodyModel := range []string{"", "wrong"} {
				t.Run(fmt.Sprintf("alias=%s/%s/model=%s", alias, encoding, bodyModel), func(t *testing.T) {
					want := alias
					if want == "" {
						want = "omni"
					}
					upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						var model string
						if encoding == "multipart" {
							if err := r.ParseMultipartForm(1 << 20); err != nil {
								t.Error(err)
							}
							model = r.FormValue("model")
							if r.FormValue("prompt") != "hello" {
								t.Error("lost prompt")
							}
						} else {
							var body struct {
								Model string `json:"model"`
								Input string `json:"input"`
							}
							if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
								t.Error(err)
							}
							model = body.Model
							if body.Input != "hello" {
								t.Error("lost input")
							}
						}
						if model != want {
							http.Error(w, "model must equal "+want, http.StatusBadRequest)
							return
						}
						if query := r.URL.Query().Get("model"); query != want {
							http.Error(w, "query model must equal "+want, http.StatusBadRequest)
							return
						}
						w.Header().Set("Content-Type", "application/json")
						fmt.Fprint(w, `{"data":[]}`)
					})
					desired := ""
					if alias != "" {
						desired = `{"launch":{"entrypoint":["vllm"],"argv":["serve","/model","--served-model-name","` + alias + `"]}}`
					}
					p, _, key, _, closeUpstream := newAccountingProxyWithLaunch(t, upstream, &store.Deployment{TenantID: 1, Engine: "vllm"}, desired)
					defer closeUpstream()
					body := new(bytes.Buffer)
					contentType, path := "application/json", "/v1/embeddings"
					if encoding == "multipart" {
						writer := multipart.NewWriter(body)
						if bodyModel != "" {
							_ = writer.WriteField("model", bodyModel)
						}
						_ = writer.WriteField("prompt", "hello")
						_ = writer.Close()
						contentType, path = writer.FormDataContentType(), "/v1/audio/transcriptions"
					} else {
						fields := map[string]string{"input": "hello"}
						if bodyModel != "" {
							fields["model"] = bodyModel
						}
						_ = json.NewEncoder(body).Encode(fields)
					}
					req := httptest.NewRequest(http.MethodPost, "/serve/omni"+path+"?model=wrong-query", body)
					req.Header.Set("Content-Type", contentType)
					req.Header.Set("Authorization", "Bearer "+key)
					rec := httptest.NewRecorder()
					p.Handler()(rec, req)
					if rec.Code != http.StatusOK {
						t.Fatalf("%d %s", rec.Code, rec.Body)
					}
					if n := p.balancer.inflight("omni-instance"); n != 0 {
						t.Errorf("leaked %d leases", n)
					}
				})
			}
		}
	}
}

func TestOwnAddressLeavesEmptyAndOpaqueBodiesAlone(t *testing.T) {
	p, _, key, _, closeUpstream := newAccountingProxyFor(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}), &store.Deployment{TenantID: 1, Engine: "callable", CatalogSelectionSnapshot: bianqueSnapshot})
	defer closeUpstream()
	for _, target := range []string{"/serve/omni/v1/models", "/serve/omni/api/v4/bianque-threshold"} {
		rec := callGateway(p, key, http.MethodGet, target, "", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("empty GET %s: %d %s", target, rec.Code, rec.Body)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/serve/omni/v1/realtime?model=wrong", nil)
	req.Header.Set("Upgrade", "websocket")
	rec := httptest.NewRecorder()
	addressed, _, cleanup, handled := p.openServeAddress(rec, req)
	defer cleanup()
	if handled || addressed.URL.Query().Get("model") != "omni" {
		t.Fatalf("websocket address binding: %v %s", handled, addressed.URL)
	}
	if strings.Contains(req.URL.RawQuery, "omni") {
		t.Fatal("modified original URL")
	}
}
