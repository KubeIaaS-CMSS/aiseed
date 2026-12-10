package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
)

func TestAPIKeyAdmissionAPI(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	signer, err := auth.NewTokenSigner("platform-token-test-secret", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	user, err := managementSessionTestToken(t, rig.st, signer, auth.Claims{UserID: 2, Username: "user", Role: "user"})
	if err != nil {
		t.Fatal(err)
	}

	// An administrator creates a key with admission limits.
	created := rig.do(rig.session, http.MethodPost, "/api/v1/apikeys", `{"name":"limited","max_concurrent":4,"max_rpm":120}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create with admission = %d %s", created.Code, created.Body)
	}
	list := rig.do(rig.session, http.MethodGet, "/api/v1/apikeys", "")
	body := list.Body.String()
	if list.Code != http.StatusOK || !strings.Contains(body, `"max_concurrent":4`) || !strings.Contains(body, `"max_rpm":120`) {
		t.Fatalf("list lacks limits: %d %s", list.Code, body)
	}

	// Limits are editable afterwards.
	prefix := strings.Split(strings.SplitN(body, `"prefix":"`, 2)[1], `"`)[0]
	if rec := rig.do(rig.session, http.MethodPut, "/api/v1/apikeys/"+prefix+"/admission", `{"max_concurrent":8,"max_rpm":60}`); rec.Code != http.StatusNoContent {
		t.Fatalf("set admission = %d %s", rec.Code, rec.Body)
	}
	list = rig.do(rig.session, http.MethodGet, "/api/v1/apikeys", "")
	if body = list.Body.String(); !strings.Contains(body, `"max_concurrent":8`) || !strings.Contains(body, `"max_rpm":60`) {
		t.Fatalf("list after edit: %s", body)
	}

	// Negative values are refused at both entries.
	if rec := rig.do(rig.session, http.MethodPost, "/api/v1/apikeys", `{"name":"bad","max_concurrent":-1}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("create negative = %d %s", rec.Code, rec.Body)
	}
	if rec := rig.do(rig.session, http.MethodPut, "/api/v1/apikeys/"+prefix+"/admission", `{"max_concurrent":0,"max_rpm":-1}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("edit negative = %d %s", rec.Code, rec.Body)
	}
	// Both fields are required on the edit route.
	if rec := rig.do(rig.session, http.MethodPut, "/api/v1/apikeys/"+prefix+"/admission", `{"max_concurrent":1}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("partial edit = %d %s", rec.Code, rec.Body)
	}
	// A missing key is a 404, not a silent success.
	if rec := rig.do(rig.session, http.MethodPut, "/api/v1/apikeys/missing/admission", `{"max_concurrent":1,"max_rpm":1}`); rec.Code != http.StatusNotFound {
		t.Fatalf("edit missing key = %d %s", rec.Code, rec.Body)
	}

	// A non-administrator cannot state limits anywhere.
	if rec := rig.do(user, http.MethodPost, "/api/v1/apikeys", `{"name":"user-key","max_rpm":10}`); rec.Code != http.StatusForbidden {
		t.Fatalf("user create with admission = %d %s", rec.Code, rec.Body)
	}
	if rec := rig.do(user, http.MethodPut, "/api/v1/apikeys/"+prefix+"/admission", `{"max_concurrent":1,"max_rpm":1}`); rec.Code != http.StatusForbidden {
		t.Fatalf("user edit admission = %d %s", rec.Code, rec.Body)
	}
	if rec := rig.do("", http.MethodPut, "/api/v1/apikeys/"+prefix+"/admission", `{"max_concurrent":1,"max_rpm":1}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous edit admission = %d", rec.Code)
	}
}
