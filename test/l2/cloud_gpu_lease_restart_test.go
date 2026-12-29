//go:build multiproc

package l2

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/provider"
	"aiseed.ai/aiseed/internal/server/store"
	cloudstore "aiseed.ai/aiseed/internal/server/store/zstack/cloud"
)

// The database is seeded at the durable boundary after an interrupted request.
// The restarted production binary must resolve both outcomes using provider reads.
func TestCloudGPULeasesConvergeOnServerRestart(t *testing.T) {
	var reads, rejected atomic.Int32
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Query().Get("q"), "uuid=")
		state := map[string]string{"gpu-reserve": "Disabled", "gpu-release": "Enabled"}[id]
		if r.Method != http.MethodGet || r.URL.Path != "/v1/gpu-device/gpu-devices" ||
			len(r.URL.Query()) != 1 || r.URL.Query().Get("q") != "uuid="+id || state == "" ||
			!strings.HasPrefix(r.Header.Get("Authorization"), "ZStack fixture-key:") || r.Header.Get("Date") == "" {
			rejected.Add(1)
			http.Error(w, "unexpected Cloud operation", http.StatusBadRequest)
			return
		}
		reads.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"inventories":[{"uuid":%q,"hostUuid":"fixture-host","state":%q}]}`, id, state)
	}))
	t.Cleanup(cloud.Close)

	data, logs := t.TempDir(), t.TempDir()
	h := &streamHarness{port: freePort(t), dataDir: data, serverBin: buildBinary(t, "./cmd/aiseed")}
	h.base = "http://127.0.0.1:" + h.port
	var process *exec.Cmd
	t.Cleanup(func() { stopProcess(process) })
	start := func(name string) {
		t.Helper()
		h.serverLog = filepath.Join(logs, name+".log")
		process = startStreamServer(t, h)
	}
	stop := func() {
		stopProcess(process)
		process = nil
	}
	start("initial")
	stop()

	master, err := os.ReadFile(filepath.Join(data, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	box, err := auth.NewSecretbox(string(master))
	if err != nil {
		t.Fatal(err)
	}
	creds := mustJSON(t, provider.Credentials{Endpoint: cloud.URL, PublicKey: "fixture-key", PrivateKey: "fixture-secret"})
	cipher, err := box.Encrypt(creds)
	if err != nil {
		t.Fatal(err)
	}
	withStore := func(fn func(*store.Store)) {
		t.Helper()
		st, err := store.Open(filepath.Join(data, "aiseed.db"), bus.New())
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		fn(st)
	}
	type scenario struct {
		gpu, before, after, code string
		leaseID                  uint
	}
	cases := []scenario{
		{gpu: "gpu-reserve", before: cloudstore.CloudLeaseReservePending, after: cloudstore.CloudLeaseReserved, code: "confirmed_reserved"},
		{gpu: "gpu-release", before: cloudstore.CloudLeaseReleasePending, after: cloudstore.CloudLeaseReleased, code: "confirmed_released"},
	}
	var tenantID uint
	withStore(func(st *store.Store) {
		tenant, err := st.DefaultTenant()
		if err != nil {
			t.Fatal(err)
		}
		tenantID = tenant.ID
		p, err := st.CreateProvider(&store.Provider{Name: "fixture-cloud", TenantID: tenantID, Kind: "zstack", CredsCipher: cipher})
		if err != nil {
			t.Fatal(err)
		}
		ledger := st.CloudLedger()
		if err := ledger.SaveCloudHostSnapshot(cloudstore.CloudHost{ProviderID: p.ID, ExternalID: "fixture-host"}); err != nil {
			t.Fatal(err)
		}
		hosts, err := ledger.CloudHosts(p.ID)
		if err != nil || len(hosts) != 1 {
			t.Fatalf("fixture hosts = %v, err = %v", hosts, err)
		}
		if err := st.SetTenantQuota(tenantID, store.QuotaGPUCards, 2, 0); err != nil {
			t.Fatal(err)
		}
		for i := range cases {
			c := &cases[i]
			lease, err := ledger.CreateCloudResourceLease(&cloudstore.CloudResourceLease{
				OperationID: c.gpu, TenantID: tenantID, ProviderID: p.ID, CloudHostID: hosts[0].ID,
				ResourceType: "gpu", ResourceID: c.gpu, Amount: 1, Unit: "device", State: c.before,
			})
			if err != nil {
				t.Fatal(err)
			}
			c.leaseID = lease.ID
			if err := st.ReserveTenantResourcesPending(tenantID, "cloud_lease", lease.ID, map[string]int64{store.QuotaGPUCards: 1}); err != nil {
				t.Fatal(err)
			}
			if c.before == cloudstore.CloudLeaseReleasePending {
				if err := st.BeginTenantReservationRelease(tenantID, "cloud_lease", lease.ID); err != nil {
					t.Fatal(err)
				}
			}
		}
		_, usage, err := st.TenantQuota(tenantID, store.QuotaGPUCards)
		if err != nil || usage.Reserved != 2 || usage.Running != 0 {
			t.Fatalf("fixture quota = %+v, err = %v", usage, err)
		}
	})

	verifyRecovery := func(name string) {
		t.Helper()
		start(name)
		response, body := authedDo(t, http.MethodGet, h.base, login(t, h.base), "/api/v1/tenant/quotas", nil)
		var quotas struct {
			Items []struct {
				Dimension       string
				Limit, Reserved int64
				Running         int64
			}
		}
		if err := json.Unmarshal(body, &quotas); response.StatusCode != http.StatusOK || err != nil {
			t.Fatalf("read recovered quota = %d, err = %v", response.StatusCode, err)
		}
		found := false
		for _, row := range quotas.Items {
			if row.Dimension == store.QuotaGPUCards {
				found = row.Limit == 2 && row.Reserved == 1 && row.Running == 0
			}
		}
		if !found {
			t.Fatalf("expected one protected GPU after %s: %s", name, body)
		}
		stop()
		withStore(func(st *store.Store) {
			for _, c := range cases {
				lease, err := st.CloudLedger().CloudResourceLeaseByID(c.leaseID)
				if err != nil || lease.TenantID != tenantID || lease.State != c.after || lease.ErrorCode != c.code {
					t.Fatalf("recovered lease for %s = %+v, err = %v", c.gpu, lease, err)
				}
			}
		})
		if reads.Load() != 2 || rejected.Load() != 0 {
			t.Fatalf("provider operations after %s: reads=%d unexpected=%d", name, reads.Load(), rejected.Load())
		}
	}
	verifyRecovery("recovery")
	verifyRecovery("second-restart")
}
