package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestContainerResourceSettingsRequireAdminAndTypedValues(t *testing.T) {
	st, err := store.Open("file:"+t.Name()+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	signer, member := roleTestToken(t, st, "member")
	_, admin := roleTestToken(t, st, "admin")
	router := Router(Deps{Store: st, AuthSigner: signer})
	call := func(token, body string) int {
		req := httptest.NewRequest(http.MethodPut, "/api/v1/settings/container_resources", strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec.Code
	}
	const valid = `{"cpu_per_card_millis":2500,"memory_per_card_bytes":8589934592}`
	if code := call("", valid); code != http.StatusUnauthorized {
		t.Fatalf("anonymous=%d", code)
	}
	if code := call(member, valid); code != http.StatusForbidden {
		t.Fatalf("member=%d", code)
	}
	if raw := st.GetSetting(store.SettingContainerResources); raw != "" {
		t.Fatalf("refused write persisted %s", raw)
	}
	for _, bad := range []string{`null`, `[]`, `true`, `{"cpu_per_card_millis":null}`, `{"cpu_per_card_millis":-1}`, `{"memory_per_card_bytes":1.2}`, `{"cpu_per_card_millis":"4"}`, `{`} {
		if code := call(admin, bad); code != http.StatusBadRequest {
			t.Fatalf("%s=%d", bad, code)
		}
	}
	if code := call(admin, valid); code != http.StatusOK {
		t.Fatalf("admin=%d", code)
	}
	if got := st.ContainerResourcePolicy(); got.CPUPerCardMillis != 2500 || got.MemoryPerCardBytes != 8<<30 {
		t.Fatalf("stored=%+v", got)
	}
}
