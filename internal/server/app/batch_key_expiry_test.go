package app

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/api"
	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/batch"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/proxy"
	"aiseed.ai/aiseed/internal/server/proxy/storeplane"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestRunningBatchStopsSendingWhenTenantIsSuspended(t *testing.T) {
	for _, tc := range []struct {
		name    string
		withKey bool
	}{{"api key", true}, {"console", false}} {
		t.Run(tc.name, func(t *testing.T) { testRunningBatchTenantSuspension(t, tc.withKey) })
	}
}

func testRunningBatchTenantSuspension(t *testing.T, withKey bool) {
	synctest.Test(t, func(t *testing.T) {
		st, err := store.Open("file:batch_tenant_suspension?mode=memory&cache=shared", bus.New())
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		tenantA, err := st.DefaultTenant()
		if err != nil {
			t.Fatal(err)
		}
		tenantB, err := st.CreateTenant("batch-peer", "Batch peer", 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		node, err := st.RegisterNode("batch-node", store.HashToken("node"), "batch-node")
		if err != nil {
			t.Fatal(err)
		}
		owners := make([]batch.Owner, 0, 2)
		for i, tenant := range []*store.Tenant{tenantA, tenantB} {
			if err := st.SetTenantQuota(tenant.ID, store.QuotaConcurrentRequest, 0, 0); err != nil {
				t.Fatal(err)
			}
			model, err := st.UpsertModel(&store.Model{TenantID: tenant.ID, Source: "huggingface", SourceID: "test/batch", Name: "batch"})
			if err != nil {
				t.Fatal(err)
			}
			dep, err := st.CreateDeployment(&store.Deployment{TenantID: tenant.ID, ModelID: model.ID, NodeID: node.ID, Name: "allowed", ServedName: "allowed", Engine: "vllm", State: store.DeployActive})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.CreateInstance(&store.Instance{UUID: fmt.Sprintf("batch-tenant-%d", i), DeploymentID: dep.ID, NodeID: node.ID, State: proto.InstRunning, APIPort: 30000 + i}); err != nil {
				t.Fatal(err)
			}
			owner := consoleOwner(api.BatchCaller{TenantID: tenant.ID, UserID: 7})
			if withKey {
				owner.UserID = 0
				key, err := st.CreateAPIKeyForTenant("batch-key", owner.UserID, tenant.ID)
				if err != nil {
					t.Fatal(err)
				}
				row, ok := st.ResolveAPIKey(key)
				if !ok {
					t.Fatal("new API key did not authenticate")
				}
				owner.APIKeyID = row.KeyID
			}
			owners = append(owners, owner)
		}

		var sentA, sentB atomic.Int32
		firstA := make(chan struct{})
		resumeA := make(chan struct{})
		resume := sync.OnceFunc(func() { close(resumeA) })
		tunnel := batchExpiryTunnel{t: t, onRequest: func(dst string) {
			if dst == "127.0.0.1:30000" {
				if sentA.Add(1) == 1 {
					close(firstA)
					<-resumeA
				}
				return
			}
			sentB.Add(1)
		}}
		px := proxy.New(storeplane.New(st), noServingNetworks{}, tunnel, nil, 0)
		defer px.Close()
		svc := batch.New(batchRepo{st}, batchSender{px}, batch.Config{Dir: t.TempDir(), PerBatch: 1})
		ctx, cancel := context.WithCancel(t.Context())
		defer func() { resume(); cancel(); svc.Wait() }()
		if err := svc.Start(ctx); err != nil {
			t.Fatal(err)
		}
		request := func(owner batch.Owner) string {
			t.Helper()
			const input = `{"custom_id":"first","method":"POST","url":"/v1/chat/completions","body":{"model":"allowed","messages":[]}}
{"custom_id":"second","method":"POST","url":"/v1/chat/completions","body":{"model":"allowed","messages":[]}}
`
			file, err := svc.Upload(owner, "input.jsonl", strings.NewReader(input))
			if err != nil {
				t.Fatal(err)
			}
			job, err := svc.CreateBatch(owner, batch.CreateRequest{InputFileID: file.ID, Endpoint: "/v1/chat/completions", CompletionWindow: "24h"})
			if err != nil {
				t.Fatal(err)
			}
			return job.ID
		}
		jobA := request(owners[0])
		synctest.Wait()
		select {
		case <-firstA:
		default:
			t.Fatal("tenant A did not reach the engine before suspension")
		}
		if err := st.UpdateTenantStatus(tenantA.ID, store.TenantStatusSuspended, 0); err != nil {
			t.Fatal(err)
		}
		jobB := request(owners[1])
		resume()
		synctest.Wait()
		if a, b := sentA.Load(), sentB.Load(); a != 1 || b != 2 {
			t.Errorf("engine requests: tenant A = %d, tenant B = %d; want 1 in-flight A and 2 B", a, b)
		}
		doneA, err := st.GetBatchForTenant(jobA, tenantA.ID)
		if err != nil || doneA.Status != store.BatchCompleted || doneA.Completed != 1 || doneA.Failed != 1 {
			t.Fatalf("batch A: %+v, %v", doneA, err)
		}
		_, failed, err := svc.OpenFile(owners[0], doneA.ErrorFileID)
		if err != nil {
			t.Fatal(err)
		}
		defer failed.Close()
		result, err := io.ReadAll(failed)
		if err != nil || !strings.Contains(string(result), `"code":"TENANT_SUSPENDED"`) {
			t.Fatalf("batch A failure = %s, %v", result, err)
		}
		doneB, err := st.GetBatchForTenant(jobB, tenantB.ID)
		if err != nil || doneB.Status != store.BatchCompleted || doneB.Completed != 2 || doneB.Failed != 0 {
			t.Fatalf("batch B: %+v, %v", doneB, err)
		}
	})
}

func TestAcceptedBatchKeepsDeploymentScopeAfterKeyExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st, err := store.Open("file:batch_key_expiry?mode=memory&cache=shared", bus.New())
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		model, err := st.UpsertModel(&store.Model{Source: "huggingface", SourceID: "test/batch", Name: "batch"})
		if err != nil {
			t.Fatal(err)
		}
		node, err := st.RegisterNode("batch-node", store.HashToken("node"), "batch-node")
		if err != nil {
			t.Fatal(err)
		}
		owner := store.User{ID: 7, Username: "batch-owner", Role: "user"}
		if err := st.DB().Create(&owner).Error; err != nil {
			t.Fatal(err)
		}
		if err := st.EnsureDefaultMembership(&owner); err != nil {
			t.Fatal(err)
		}
		scope := store.APIKeyScope{Restricted: true}
		for i, name := range []string{"allowed", "denied"} {
			dep, err := st.CreateDeployment(&store.Deployment{TenantID: appDefaultTenantID(t, st), ModelID: model.ID, NodeID: node.ID, Name: name, ServedName: name, Engine: "vllm", State: store.DeployActive})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.CreateInstance(&store.Instance{UUID: name, DeploymentID: dep.ID, NodeID: node.ID, State: proto.InstRunning, APIPort: 30000 + i}); err != nil {
				t.Fatal(err)
			}
			if i == 0 {
				scope.DeploymentIDs = []uint{dep.ID}
			}
		}
		key, err := st.CreateScopedAPIKey("temporary", 7, scope)
		if err != nil {
			t.Fatal(err)
		}
		var row store.APIKey
		if err := st.DB().Where("prefix = ?", auth.PrefixOf(key)).First(&row).Error; err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(time.Second)
		if err := st.DB().Model(&row).Update("expires_at", deadline).Error; err != nil {
			t.Fatal(err)
		}
		replacement, err := st.CreateAPIKey("replacement", row.UserID)
		if err != nil {
			t.Fatal(err)
		}
		px := proxy.New(storeplane.New(st), noServingNetworks{}, batchExpiryTunnel{t: t}, nil, 0)
		defer px.Close()
		release := make(chan struct{})
		svc := batch.New(batchRepo{st}, batchExpirySender{batchSender{px}, release}, batch.Config{Dir: t.TempDir()})
		ctx, cancel := context.WithCancel(t.Context())
		if err := svc.Start(ctx); err != nil {
			cancel()
			t.Fatal(err)
		}
		defer func() { cancel(); svc.Wait() }()
		handler := dataPlane(px.ModelsHandler(), px.KeyHandler(), svc.V1Handler(batchAuth(px)), px.Handler())
		request := func(key, method, path, body string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(method, path, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+key)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			return rec
		}
		const input = `{"custom_id":"a","method":"POST","url":"/v1/chat/completions","body":{"model":"allowed","messages":[]}}
{"custom_id":"b","method":"POST","url":"/v1/chat/completions","body":{"model":"denied","messages":[]}}
`
		file, err := svc.Upload(batch.Owner{TenantID: row.TenantID, APIKeyID: row.ID, UserID: row.UserID}, "input.jsonl", strings.NewReader(input))
		if err != nil {
			t.Fatal(err)
		}
		body := fmt.Sprintf(`{"input_file_id":%q,"endpoint":"/v1/chat/completions","completion_window":"24h"}`, file.ID)
		created := request(key, http.MethodPost, "/v1/batches", body)
		var job struct{ ID string }
		if created.Code != http.StatusOK || json.Unmarshal(created.Body.Bytes(), &job) != nil || job.ID == "" {
			t.Fatalf("create: %d %s", created.Code, created.Body)
		}
		synctest.Wait()
		time.Sleep(time.Until(deadline))
		for _, req := range []struct{ method, path, body string }{
			{http.MethodGet, "/v1/files/" + file.ID + "/content", ""},
			{http.MethodPost, "/v1/batches", body},
		} {
			got := request(key, req.method, req.path, req.body)
			if got.Code != http.StatusUnauthorized || !strings.Contains(got.Body.String(), `"code":"invalid_api_key"`) {
				t.Fatalf("expired key: %s %s = %d %s", req.method, req.path, got.Code, got.Body)
			}
		}
		close(release)
		synctest.Wait()
		done, err := st.GetBatchForTenant(job.ID, appDefaultTenantID(t, st))
		if err != nil || done.Status != store.BatchCompleted || done.Completed != 1 || done.Failed != 1 {
			t.Fatalf("batch after expiry: %+v, %v", done, err)
		}
		for _, result := range []struct{ id, evidence string }{
			{done.OutputFileID, `"custom_id":"a"`},
			{done.ErrorFileID, "MODEL_ACCESS_DENIED"},
		} {
			got := request(replacement, http.MethodGet, "/v1/files/"+result.id+"/content", "")
			if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), result.evidence) {
				t.Fatalf("same-user replacement: %d %s, want %q", got.Code, got.Body, result.evidence)
			}
		}
	})
}

type batchExpirySender struct {
	batchSender
	release <-chan struct{}
}

func (s batchExpirySender) Send(ctx context.Context, owner batch.Owner, path string, body []byte) batch.Reply {
	select {
	case <-s.release:
		return s.batchSender.Send(ctx, owner, path, body)
	case <-ctx.Done():
		return batch.Reply{Err: ctx.Err()}
	}
}

// net.Pipe lets the HTTP transport run without preventing the fake clock from advancing.
type batchExpiryTunnel struct {
	t         *testing.T
	onRequest func(dst string)
}

func (batchExpiryTunnel) Online(string) bool { return true }

func (h batchExpiryTunnel) OpenTunnel(_ context.Context, node, dst string) (net.Conn, error) {
	if node != "batch-node" || (dst != "127.0.0.1:30000" && (h.onRequest == nil || dst != "127.0.0.1:30001")) {
		h.t.Errorf("unexpected tunnel %s %s", node, dst)
		return nil, fmt.Errorf("unexpected tunnel %s %s", node, dst)
	}
	client, engine := net.Pipe()
	go func() {
		defer engine.Close()
		req, err := http.ReadRequest(bufio.NewReader(engine))
		if err != nil {
			h.t.Errorf("engine read: %v", err)
			return
		}
		defer req.Body.Close()
		var body struct{ Model string }
		if req.Method != http.MethodPost || req.URL.Path != "/v1/chat/completions" ||
			json.NewDecoder(req.Body).Decode(&body) != nil || body.Model != "allowed" {
			h.t.Errorf("engine request %s %s: %+v", req.Method, req.URL.Path, body)
			_, _ = io.WriteString(engine, "HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\n\r\n")
			return
		}
		if h.onRequest != nil {
			h.onRequest(dst)
		}
		const reply = `{"choices":[{"finish_reason":"stop"}]}`
		_, _ = fmt.Fprintf(engine, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(reply), reply)
	}()
	return client, nil
}
