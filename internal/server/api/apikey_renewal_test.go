package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestInferenceKeyRenewalAPI(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	now := time.Now().UTC().Truncate(time.Second)
	old := now.Add(3 * time.Hour)
	next := now.Add(6 * 24 * time.Hour)
	full, err := rig.st.CreateScopedAPIKeyWithExpiry("renewable", 0, store.APIKeyScope{}, &old)
	if err != nil {
		t.Fatal(err)
	}
	prefix := auth.PrefixOf(full)
	path := "/api/v1/apikeys/" + prefix + "/expiry"
	get := func(session string) dto.APIKey {
		t.Helper()
		rec := rig.do(session, http.MethodGet, "/api/v1/apikeys", "")
		var list dto.APIKeyList
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Items) != 1 ||
			strings.Contains(rec.Body.String(), full) {
			t.Fatalf("list status=%d, want one safe item", rec.Code)
		}
		return list.Items[0]
	}
	update := func(path, payload string, status int, code string) {
		t.Helper()
		rec := rig.do(rig.session, http.MethodPut, path, payload)
		if rec.Code != status || (code != "" && !strings.Contains(rec.Body.String(), `"code":"`+code+`"`)) ||
			(status == http.StatusNoContent && rec.Body.Len() != 0) {
			t.Fatalf("renewal %s=%d %s, want %d %s", payload, rec.Code, rec.Body, status, code)
		}
	}
	before := get(rig.session)
	action := before.Actions.RenewExpiry
	if action == nil || !action.MinExclusive.Equal(old) || action.RequiresConfirmation || !action.MaxInclusive.After(next) {
		t.Fatalf("active renewal action: %+v", action)
	}
	assertJSONValues(t, marshalJSONObject(t, action), map[string]any{
		"min_exclusive": old.Format(time.RFC3339), "requires_confirmation": false,
		"max_inclusive": action.MaxInclusive.Format(time.RFC3339Nano),
	})
	body := fmt.Sprintf(`{"expires_at":%q}`, next.Format(time.RFC3339))
	read := rig.mint("read")
	if rec := rig.do(read, http.MethodPut, path, body); rec.Code != http.StatusForbidden ||
		!strings.Contains(rec.Body.String(), `"code":"PLATFORM_TOKEN_READ_ONLY"`) {
		t.Fatalf("read-only credential renewed a key: %d %s", rec.Code, rec.Body)
	}
	update("/api/v1/apikeys/gw-unknown00/expiry", body, http.StatusNotFound, ErrorAPIKeyNotFound)
	for _, invalid := range []string{`{}`, `{"expires_at":null}`, `{"expires_at":"tomorrow"}`,
		fmt.Sprintf(`{"expires_at":%q}`, old.Format(time.RFC3339))} {
		update(path, invalid, http.StatusBadRequest, ErrorAPIKeyExpiryInvalid)
	}
	update(path, `{"expires_in_days":1}`, http.StatusBadRequest, "FIELD_INVALID")
	update(path, body, http.StatusNoContent, "")
	after := get(rig.session)
	if after.ID != before.ID || after.Prefix != prefix || after.ExpiresAt == nil || !after.ExpiresAt.Equal(next) ||
		after.Status != "active" || !rig.st.VerifyAPIKey(full) {
		t.Fatalf("renewal did not preserve key and update deadline: %+v", after)
	}
	var dashboard dto.DashboardSummary
	rec := rig.do(rig.session, http.MethodGet, "/api/v1/dashboard/summary", "")
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &dashboard) != nil || len(dashboard.ExpiringTokens) != 0 {
		t.Fatalf("renewed key still needs attention: %+v", dashboard.ExpiringTokens)
	}

	// Controlled precondition: a key whose previous deadline has passed.
	if err := rig.st.DB().Model(&store.APIKey{}).Where("prefix = ?", prefix).Update("expires_at", now.Add(-time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	expired := get(rig.session)
	if expired.Status != "expired" || expired.Actions.RenewExpiry == nil || !expired.Actions.RenewExpiry.RequiresConfirmation {
		t.Fatalf("expired action: %+v", expired)
	}
	update(path, body, http.StatusConflict, ErrorAPIKeyExpiryState)
	restore := fmt.Sprintf(`{"expires_at":%q,"confirm_expired":true}`, next.Format(time.RFC3339))
	update(path, restore, http.StatusNoContent, "")
	update(path, restore, http.StatusConflict, ErrorAPIKeyExpiryState)
	if err := rig.st.RevokeAPIKey(prefix); err != nil {
		t.Fatal(err)
	}
	update(path, restore, http.StatusConflict, ErrorAPIKeyExpiryState)
	if got := get(rig.session); got.Actions.RenewExpiry != nil || got.Status != "revoked" {
		t.Fatalf("revoked key has a renewal action: %+v", got)
	}
	permanent, err := rig.st.CreateAPIKey("permanent", 0)
	if err != nil {
		t.Fatal(err)
	}
	update("/api/v1/apikeys/"+auth.PrefixOf(permanent)+"/expiry", body, http.StatusConflict, ErrorAPIKeyExpiryState)
}

func TestInferenceKeyRenewalResetsReminderReadState(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	now := time.Now().UTC().Truncate(time.Second)
	deadline := now.Add(4 * tokenNoticeDay)
	full, err := rig.st.CreateScopedAPIKeyWithExpiry("renewal-reminder", 0, store.APIKeyScope{}, &deadline)
	if err != nil {
		t.Fatal(err)
	}
	prefix := auth.PrefixOf(full)
	getNotices := func() dto.NoticeList {
		t.Helper()
		rec := rig.do(rig.session, http.MethodGet, "/api/v1/notices", "")
		var list dto.NoticeList
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil {
			t.Fatalf("notices: %d %s", rec.Code, rec.Body)
		}
		return list
	}
	markRead := func(id string) {
		t.Helper()
		rec := rig.do(rig.session, http.MethodPost, "/api/v1/notices/read", fmt.Sprintf(`{"ids":[%q]}`, id))
		if rec.Code != http.StatusNoContent {
			t.Fatalf("mark read: %d %s", rec.Code, rec.Body)
		}
	}
	renew := func(at time.Time) {
		t.Helper()
		rec := rig.do(rig.session, http.MethodPut, "/api/v1/apikeys/"+prefix+"/expiry",
			fmt.Sprintf(`{"expires_at":%q}`, at.Format(time.RFC3339)))
		if rec.Code != http.StatusNoContent {
			t.Fatalf("renewal: %d %s", rec.Code, rec.Body)
		}
	}
	before := getNotices()
	if len(before.Notices) != 1 || before.Unread != 1 || before.Notices[0].TokenExpiry == nil ||
		before.Notices[0].TokenExpiry.ThresholdDays != 5 {
		t.Fatalf("expected one unread five-day reminder: %+v", before)
	}
	oldID := before.Notices[0].ID
	markRead(oldID)
	if read := getNotices(); read.Unread != 0 || len(read.Notices) != 1 || !read.Notices[0].Read {
		t.Fatalf("initial reminder was not marked read: %+v", read)
	}

	// Stay in the same threshold so only the changed deadline resets the notice.
	renew(deadline.Add(12 * time.Hour))
	markRead(oldID)
	after := getNotices()
	if len(after.Notices) != 1 || after.Unread != 1 || after.Notices[0].Read || after.Notices[0].ID == oldID ||
		after.Notices[0].TokenExpiry == nil || after.Notices[0].TokenExpiry.ThresholdDays != 5 ||
		after.Notices[0].TokenExpiry.Prefix != prefix {
		t.Fatalf("renewal reused an old reminder or read mark: %+v", after)
	}
	markRead(after.Notices[0].ID)
	if read := getNotices(); read.Unread != 0 || len(read.Notices) != 1 || !read.Notices[0].Read {
		t.Fatalf("new reminder cannot be marked read: %+v", read)
	}
	renew(now.Add(6 * tokenNoticeDay))
	if list := getNotices(); len(list.Notices) != 0 || list.Unread != 0 {
		t.Fatalf("renewal outside the reminder window left a notice: %+v", list)
	}
	var dashboard dto.DashboardSummary
	rec := rig.do(rig.session, http.MethodGet, "/api/v1/dashboard/summary", "")
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &dashboard) != nil || len(dashboard.ExpiringTokens) != 0 {
		t.Fatalf("renewal outside the reminder window left an attention item: %d %+v", rec.Code, dashboard.ExpiringTokens)
	}
}
