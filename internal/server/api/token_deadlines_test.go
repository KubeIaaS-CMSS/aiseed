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

func TestTokenNoticeThresholds(t *testing.T) {
	deadline := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	row := store.TokenDeadline{ID: 9, Kind: store.TokenKindInference, Prefix: "gw-example", CreatedAt: deadline.Add(-10 * tokenNoticeDay), ExpiresAt: deadline}
	seen := map[string]bool{}
	for _, days := range []int{5, 3, 1} {
		at := deadline.Add(-time.Duration(days) * tokenNoticeDay)
		n := tokenExpiryNotice(row, at)
		if n.TokenExpiry.ThresholdDays != days || n.TokenExpiry.RemainingSeconds != int64(days*86400) ||
			!n.PublishedAt.Equal(at) || seen[n.ID] {
			t.Fatalf("new stage at %d days = %+v / %+v", days, n, n.TokenExpiry)
		}
		list := dto.NoticeList{}
		appendTokenNotices(&list, []store.TokenDeadline{row}, seen, at)
		if list.Unread != 1 {
			t.Fatalf("new stage was already read: %+v", list)
		}
		seen[n.ID] = true
		list = dto.NoticeList{}
		appendTokenNotices(&list, []store.TokenDeadline{row}, seen, at.Add(time.Second))
		if list.Unread != 0 || len(list.Notices) != 1 || !list.Notices[0].Read || list.Notices[0].ID != n.ID {
			t.Fatalf("read reminder repeated: %+v", list)
		}
	}
	if tokenRemaining(&deadline, deadline) != nil || tokenRemaining(nil, deadline) != nil {
		t.Fatal("expired or permanent token reported remaining time")
	}
	if seconds := tokenRemaining(&deadline, deadline.Add(-time.Nanosecond)); seconds == nil || *seconds != 0 {
		t.Fatalf("last fractional second lost: %v", seconds)
	}
}

func TestTokenRemindersInOverviewAndNotices(t *testing.T) {
	rig := newTokenRig(t)
	t.Cleanup(func() { _ = rig.st.Close() })
	deadline := time.Now().UTC().Add(4 * tokenNoticeDay).Truncate(time.Second)
	soon := deadline.Format(time.RFC3339)
	gateway := rig.do(rig.session, "POST", "/api/v1/apikeys", fmt.Sprintf(`{"name":"gateway-soon","expires_at":%q}`, soon))
	platform := rig.do(rig.session, "POST", "/api/v1/platform-tokens", fmt.Sprintf(`{"name":"platform-soon","expires_at":%q}`, soon))
	if gateway.Code != http.StatusCreated || platform.Code != http.StatusCreated {
		t.Fatalf("create: %d %s / %d %s", gateway.Code, gateway.Body, platform.Code, platform.Body)
	}
	var g struct{ Key string }
	var p dto.PlatformTokenCreated
	if json.Unmarshal(gateway.Body.Bytes(), &g) != nil || json.Unmarshal(platform.Body.Bytes(), &p) != nil {
		t.Fatal("bad create response")
	}
	for _, endpoint := range []string{"/api/v1/apikeys", "/api/v1/platform-tokens"} {
		rec := rig.do(rig.session, "GET", endpoint, "")
		var list struct {
			Items []struct {
				Remaining *int64 `json:"remaining_seconds"`
			} `json:"items"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Items) != 1 ||
			list.Items[0].Remaining == nil || *list.Items[0].Remaining <= 3*86400 {
			t.Fatalf("%s did not return remaining time: %d %s", endpoint, rec.Code, rec.Body)
		}
	}
	get := func(credential, endpoint string, out any) {
		t.Helper()
		rec := rig.do(credential, "GET", endpoint, "")
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), out) != nil {
			t.Fatalf("%s: %d %s", endpoint, rec.Code, rec.Body)
		}
		if strings.Contains(rec.Body.String(), g.Key) || strings.Contains(rec.Body.String(), p.Token) {
			t.Fatalf("%s returned a credential", endpoint)
		}
	}
	var dashboard dto.DashboardSummary
	var notices dto.NoticeList
	get(rig.session, "/api/v1/dashboard/summary", &dashboard)
	get(rig.session, "/api/v1/notices", &notices)
	if len(dashboard.ExpiringTokens) != 2 || len(notices.Notices) != 2 || notices.Unread != 2 {
		t.Fatalf("missing reminders: %+v / %+v", dashboard.ExpiringTokens, notices)
	}
	first := notices.Notices[0]
	if first.Kind != "token_expiry" || first.TokenExpiry == nil || first.TokenExpiry.ThresholdDays != 5 {
		t.Fatalf("bad notice: %+v", first)
	}
	for range 2 {
		read := rig.do(rig.session, "POST", "/api/v1/notices/read", fmt.Sprintf(`{"ids":[%q]}`, first.ID))
		if read.Code != http.StatusNoContent {
			t.Fatalf("read: %d %s", read.Code, read.Body)
		}
	}
	if err := rig.st.DeleteNoticeReadsExcept(nil); err != nil {
		t.Fatal(err)
	}
	get(rig.session, "/api/v1/notices", &notices)
	if notices.Unread != 1 || !notices.Notices[0].Read || notices.Notices[0].ID != first.ID {
		t.Fatalf("publisher refresh lost a read mark: %+v", notices)
	}
	dashboard = dto.DashboardSummary{}
	get(p.Token, "/api/v1/dashboard/summary", &dashboard)
	get(p.Token, "/api/v1/notices", &notices)
	if len(dashboard.ExpiringTokens) != 0 || len(notices.Notices) != 0 {
		t.Fatal("a platform credential can read session-only reminders")
	}
	if err := rig.st.RevokeAPIKey(auth.PrefixOf(g.Key)); err != nil {
		t.Fatal(err)
	}
	if rec := rig.do(rig.session, "DELETE", fmt.Sprintf("/api/v1/platform-tokens/%d", p.Item.ID), ""); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke: %d %s", rec.Code, rec.Body)
	}
	get(rig.session, "/api/v1/dashboard/summary", &dashboard)
	get(rig.session, "/api/v1/notices", &notices)
	if len(dashboard.ExpiringTokens) != 0 || len(notices.Notices) != 0 || notices.Unread != 0 {
		t.Fatal("revocation left stale reminders")
	}
}
