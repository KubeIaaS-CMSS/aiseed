package api

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestAPIKeyExpiryWire(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	const path = "/api/v1/apikeys"
	deadline := time.Now().In(time.FixedZone("UTC+8", 8*60*60)).Truncate(time.Second).Add(7 * 24 * time.Hour)
	for _, invalid := range []string{
		`7`, `true`, `""`, `"2026-12-31"`, `"2026-12-31T00:00:00"`, `"2026-02-30T00:00:00Z"`,
		`"2000-01-01T00:00:00Z"`, `"9999-01-01T00:00:00Z"`,
	} {
		rec := rig.do(rig.session, http.MethodPost, path, `{"name":"bad","expires_at":`+invalid+`}`)
		var productError struct {
			Code   string         `json:"code"`
			Params map[string]any `json:"params"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &productError); err != nil || rec.Code != http.StatusBadRequest ||
			productError.Code != "API_KEY_EXPIRY_INVALID" {
			t.Fatalf("expiry %s: %d %s", invalid, rec.Code, rec.Body)
		}
		if productError.Params["max"] != float64(store.MaxTokenExpiryDays) {
			t.Fatalf("expiry %s: params must carry the upper bound, got %v", invalid, productError.Params)
		}
	}
	for _, body := range []string{
		`{"name":"obsolete","expires_in_days":7}`,
		`{"name":"typo","expire_at":null}`,
	} {
		rec := rig.do(rig.session, http.MethodPost, path, body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"FIELD_INVALID"`) {
			t.Fatalf("unknown field accepted: %d %s", rec.Code, rec.Body)
		}
	}
	before := time.Now()
	list := rig.do(rig.session, http.MethodGet, path, "")
	var empty dto.APIKeyList
	if err := json.Unmarshal(list.Body.Bytes(), &empty); err != nil || list.Code != http.StatusOK ||
		empty.Items == nil || len(empty.Items) != 0 || empty.Total != 0 ||
		empty.ExpiryPolicy.MinExclusive.Before(before) || empty.ExpiryPolicy.MinExclusive.After(time.Now()) ||
		empty.ExpiryPolicy.MaxInclusive.Sub(empty.ExpiryPolicy.MinExclusive) != 3650*24*time.Hour {
		t.Fatalf("empty list after failures: %d %s", list.Code, list.Body)
	}
	makeKey := func(body string) string {
		t.Helper()
		rec := rig.do(rig.session, http.MethodPost, path, body)
		var out map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusCreated ||
			len(out) != 2 || out["name"] == "" || !strings.HasPrefix(out["key"], "gw-") {
			t.Fatalf("create response shape: status=%d err=%v", rec.Code, err)
		}
		return out["key"]
	}
	makeKey(`{"name":"default"}`)
	makeKey(`{"name":"explicit-null","expires_at":null}`)
	full := makeKey(`{"name":"dated","expires_at":"` + deadline.Format(time.RFC3339) + `"}`)
	checkList := func(bearer, wantStatus string, wantActions map[string]any, checkDeadline bool) {
		t.Helper()
		rec := rig.do(bearer, http.MethodGet, path, "")
		var list struct {
			Items           []map[string]any `json:"items"`
			Total           int              `json:"total"`
			ExpiryPolicy    map[string]any   `json:"expiry_policy"`
			CreateAdmission bool             `json:"create_admission"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil ||
			rec.Code != http.StatusOK || list.Total != 3 || len(list.Items) != 3 || strings.Contains(rec.Body.String(), full) {
			t.Fatalf("list: code=%d total=%d err=%v", rec.Code, list.Total, err)
		}
		if wantAdmission := bearer == rig.session; list.CreateAdmission != wantAdmission {
			t.Fatalf("create_admission=%v, want %v", list.CreateAdmission, wantAdmission)
		}
		for _, row := range list.Items {
			expires, exists := row["expires_at"]
			if _, leaked := row["key"]; leaked || !exists {
				t.Fatal("list item lacks expires_at or includes a secret")
			}
			if row["name"] != "dated" {
				if expires != nil || row["status"] != "active" {
					t.Fatalf("unbounded key: expires_at=%v status=%v", expires, row["status"])
				}
				if _, ok := row["actions"].(map[string]any)["renew_expiry"]; ok {
					t.Fatal("unbounded key offers renewal")
				}
				continue
			}
			actions := row["actions"].(map[string]any)
			renewal, offered := actions["renew_expiry"]
			if allowed, _ := wantActions["revoke"].(bool); offered != allowed {
				t.Fatalf("unexpected renewal action: %v", actions)
			}
			if offered {
				renew := renewal.(map[string]any)
				minimum := expires
				if wantStatus == "expired" {
					minimum = list.ExpiryPolicy["min_exclusive"]
				}
				if len(renew) != 3 || renew["requires_confirmation"] != (wantStatus == "expired") ||
					renew["max_inclusive"] != list.ExpiryPolicy["max_inclusive"] ||
					renew["min_exclusive"] != minimum {
					t.Fatalf("incorrect renewal policy: %v", renew)
				}
				delete(actions, "renew_expiry")
			}
			if row["prefix"] != auth.PrefixOf(full) || row["status"] != wantStatus || !reflect.DeepEqual(actions, wantActions) {
				t.Fatalf("dated key has wrong prefix/status/actions: %v %v", row["status"], row["actions"])
			}
			if checkDeadline {
				if expires != deadline.UTC().Format(time.RFC3339) {
					t.Fatalf("deadline=%v, want %v", expires, deadline.UTC())
				}
			}
		}
	}
	allowed := map[string]any{"edit_scope": true, "edit_priority": true, "edit_admission": true, "revoke": true, "suspend": true, "resume": false}
	expired := map[string]any{"edit_scope": true, "edit_priority": true, "edit_admission": true, "revoke": true, "suspend": false, "resume": false}
	readOnly := map[string]any{"edit_scope": false, "edit_priority": false, "edit_admission": false, "revoke": false, "suspend": false, "resume": false}
	checkList(rig.session, "active", allowed, true)
	checkList(rig.mint("read"), "active", readOnly, true)
	if err := rig.st.DB().Model(&store.APIKey{}).Where("prefix = ?", auth.PrefixOf(full)).
		Update("expires_at", time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)).Error; err != nil {
		t.Fatal(err)
	}
	checkList(rig.session, "expired", expired, false)
	if rec := rig.do(rig.session, http.MethodDelete, path+"/"+auth.PrefixOf(full), ""); rec.Code != http.StatusOK {
		t.Fatalf("revoking expired key: %d %s", rec.Code, rec.Body)
	}
	checkList(rig.session, "revoked", readOnly, false)
}
