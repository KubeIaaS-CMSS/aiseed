package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/store"
)

func auditAPICall(t *testing.T, h http.Handler, token, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestTenantAuditExportAndIntegrityAreTenantScoped(t *testing.T) {
	rig := newTenantRouteRoleRig(t)
	viewer := rig.token(t, auth.TenantRoleViewer)

	first := &store.AuditEvent{TenantID: 1, ActorTenantID: 1, Action: "tenant.first", ResultCode: "OK"}
	second := &store.AuditEvent{TenantID: 1, ActorTenantID: 1, Action: "tenant.second", ResultCode: "OK"}
	other := &store.AuditEvent{TenantID: 2, ActorTenantID: 2, Action: "other.hidden", ResultCode: "OK"}
	target := uint(1)
	cross := &store.AuditEvent{TenantID: 1, ActorTenantID: 2, TargetTenantID: &target, Action: "platform.cross", ResultCode: "OK", Reason: "incident review"}
	for _, event := range []*store.AuditEvent{first, second, other, cross} {
		if err := rig.st.AppendAuditEvent(event); err != nil {
			t.Fatal(err)
		}
	}

	if rec := auditAPICall(t, rig.h, "", http.MethodGet, "/api/v1/tenant/audit/export", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous export status=%d", rec.Code)
	}

	// A viewer may read its own tenant's ledger but never another tenant's
	// event or a cross-tenant platform event.
	rec := auditAPICall(t, rig.h, viewer, http.MethodGet, "/api/v1/tenant/audit/export?limit=1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("export page1 status=%d body=%s", rec.Code, rec.Body)
	}
	var page1 struct {
		TenantID    uint   `json:"tenant_id"`
		AfterID     uint   `json:"after_id"`
		NextAfterID uint   `json:"next_after_id"`
		Algorithm   string `json:"algorithm"`
		Digest      string `json:"digest"`
		Integrity   struct {
			EventsChecked   int  `json:"events_checked"`
			Verified        bool `json:"verified"`
			FirstMismatchID uint `json:"first_mismatch_id"`
		} `json:"integrity"`
		Items []struct {
			ID            uint   `json:"id"`
			Action        string `json:"action"`
			IntegrityHash string `json:"integrity_hash"`
			PreviousHash  string `json:"previous_hash"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page1); err != nil {
		t.Fatalf("export page1 decode: %v body=%s", err, rec.Body)
	}
	if page1.TenantID != 1 || page1.Total != 1 || len(page1.Items) != 1 || page1.Items[0].ID != first.ID || page1.Items[0].Action != "tenant.first" {
		t.Fatalf("export page1 = %+v", page1)
	}
	if page1.NextAfterID != first.ID || page1.AfterID != 0 || page1.Algorithm != "aiseed.audit.v1" || len(page1.Digest) != 64 {
		t.Fatalf("export page1 paging/digest = %+v", page1)
	}
	if page1.Items[0].IntegrityHash == "" || page1.Integrity.EventsChecked != 1 || !page1.Integrity.Verified {
		t.Fatalf("export page1 integrity = %+v", page1)
	}
	if strings.Contains(rec.Body.String(), "other.hidden") || strings.Contains(rec.Body.String(), "platform.cross") {
		t.Fatalf("export leaked another tenant's event: %s", rec.Body)
	}

	rec = auditAPICall(t, rig.h, viewer, http.MethodGet, "/api/v1/tenant/audit/export?limit=1&after_id="+stringID(page1.NextAfterID), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("export page2 status=%d body=%s", rec.Code, rec.Body)
	}
	var page2 struct {
		NextAfterID uint `json:"next_after_id"`
		AfterID     uint `json:"after_id"`
		Items       []struct {
			ID     uint   `json:"id"`
			Action string `json:"action"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page2); err != nil {
		t.Fatalf("export page2 decode: %v", err)
	}
	if page2.AfterID != first.ID || page2.NextAfterID != 0 || page2.Total != 1 || page2.Items[0].ID != second.ID {
		t.Fatalf("export page2 = %+v body=%s", page2, rec.Body)
	}

	rec = auditAPICall(t, rig.h, viewer, http.MethodGet, "/api/v1/tenant/audit/export", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "tenant.second") || strings.Contains(rec.Body.String(), "other.hidden") || strings.Contains(rec.Body.String(), "platform.cross") {
		t.Fatalf("full export status=%d body=%s", rec.Code, rec.Body)
	}

	rec = auditAPICall(t, rig.h, viewer, http.MethodGet, "/api/v1/tenant/audit/integrity", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("integrity status=%d body=%s", rec.Code, rec.Body)
	}
	var report struct {
		EventsChecked   int  `json:"events_checked"`
		Verified        bool `json:"verified"`
		FirstMismatchID uint `json:"first_mismatch_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatalf("integrity decode: %v", err)
	}
	if report.EventsChecked != 2 || !report.Verified || report.FirstMismatchID != 0 {
		t.Fatalf("clean integrity = %+v", report)
	}

	// Tampering with a stored event is reported by id and fails the export.
	if err := rig.st.DB().Model(&store.AuditEvent{}).Where("id = ?", second.ID).Update("action", "tenant.tampered").Error; err != nil {
		t.Fatal(err)
	}
	rec = auditAPICall(t, rig.h, viewer, http.MethodGet, "/api/v1/tenant/audit/integrity", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("tampered integrity status=%d body=%s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Verified || report.FirstMismatchID != second.ID || report.EventsChecked != 2 {
		t.Fatalf("tampered integrity = %+v", report)
	}
	rec = auditAPICall(t, rig.h, viewer, http.MethodGet, "/api/v1/tenant/audit/export", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"verified":false`) || !strings.Contains(rec.Body.String(), `"first_mismatch_id":`) {
		t.Fatalf("tampered export status=%d body=%s", rec.Code, rec.Body)
	}
}

func TestAuditRetentionRouteRequiresAdminAndRecordsChange(t *testing.T) {
	rig := newTenantRouteRoleRig(t)
	viewer := rig.token(t, auth.TenantRoleViewer)
	admin, err := managementSessionTestToken(t, rig.st, rig.signer, auth.Claims{Username: "audit-retention-admin", Role: "admin", TenantRole: auth.TenantRoleAdmin})
	if err != nil {
		t.Fatal(err)
	}

	rec := auditAPICall(t, rig.h, viewer, http.MethodGet, "/api/v1/audit/retention", "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"retention_days":0}` {
		t.Fatalf("default retention status=%d body=%s", rec.Code, rec.Body)
	}
	if rec := auditAPICall(t, rig.h, viewer, http.MethodPut, "/api/v1/audit/retention", `{"retention_days":30}`); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer put status=%d body=%s", rec.Code, rec.Body)
	}
	if rec := auditAPICall(t, rig.h, "", http.MethodPut, "/api/v1/audit/retention", `{"retention_days":30}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous put status=%d body=%s", rec.Code, rec.Body)
	}
	for _, body := range []string{`{}`, `{"retention_days":-1}`, `{"retention_days":3651}`, `not json`} {
		if rec := auditAPICall(t, rig.h, admin, http.MethodPut, "/api/v1/audit/retention", body); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid %s status=%d body=%s", body, rec.Code, rec.Body)
		}
	}

	rec = auditAPICall(t, rig.h, admin, http.MethodPut, "/api/v1/audit/retention", `{"retention_days":30}`)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"retention_days":30}` {
		t.Fatalf("admin put status=%d body=%s", rec.Code, rec.Body)
	}
	rec = auditAPICall(t, rig.h, admin, http.MethodGet, "/api/v1/audit/retention", "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"retention_days":30}` {
		t.Fatalf("updated retention status=%d body=%s", rec.Code, rec.Body)
	}

	rec = auditAPICall(t, rig.h, viewer, http.MethodGet, "/api/v1/tenant/audit", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"action":"audit.retention.update"`) ||
		!strings.Contains(rec.Body.String(), `previous_days`) || !strings.Contains(rec.Body.String(), `retention_days`) ||
		!strings.Contains(rec.Body.String(), `"resource_type":"audit_retention"`) {
		t.Fatalf("retention audit status=%d body=%s", rec.Code, rec.Body)
	}

	// The generic settings surface hides the policy and refuses to write it.
	if rec := auditAPICall(t, rig.h, admin, http.MethodPut, "/api/v1/settings/audit_retention", `{"retention_days":10}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), ErrorSettingHasOwnRoute) {
		t.Fatalf("generic put status=%d body=%s", rec.Code, rec.Body)
	}
	if rec := auditAPICall(t, rig.h, admin, http.MethodGet, "/api/v1/settings", ""); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "audit_retention") {
		t.Fatalf("generic get status=%d body=%s", rec.Code, rec.Body)
	}
}
