package store

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
)

func TestAPIKeyRenewalPreservesOriginalCredentialAndBinding(t *testing.T) {
	st := openAPIKeyStore(t)
	now := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	st.apiKeys.now = func() time.Time { return now }
	dep := scopeTestDeployment(t, st, "renewal-grant")
	old := now.Add(time.Minute)
	createCredentialOwner(t, st, 7)
	full, err := st.CreateScopedAPIKeyWithExpiry("renewable", 7,
		APIKeyScope{Restricted: true, DeploymentIDs: []uint{dep}}, &old)
	if err != nil {
		t.Fatal(err)
	}
	prefix := auth.PrefixOf(full)
	if err := st.SetAPIKeyPriority(prefix, APIKeyPriority{Policy: "fixed"}); err != nil {
		t.Fatal(err)
	}
	before, ok := st.ResolveAPIKey(full)
	if !ok || before.UserID != 7 || !before.Allows(dep) || before.Allows(dep+1) {
		t.Fatalf("original binding: %+v, valid=%t", before, ok)
	}
	extended := now.Add(time.Hour)
	if err := st.RenewAPIKey(prefix, extended, true); !errors.Is(err, ErrAPIKeyExpiryState) {
		t.Fatalf("confirmation on active key: %v", err)
	}
	if err := st.RenewAPIKey(prefix, extended, false); err != nil {
		t.Fatal(err)
	}
	now = old
	if got, ok := st.ResolveAPIKey(full); !ok || !reflect.DeepEqual(before, got) {
		t.Fatalf("same credential after old deadline: %+v, valid=%t", got, ok)
	}
	now = extended
	if st.VerifyAPIKey(full) {
		t.Fatal("accepted key at its new deadline")
	}
	restored := now.Add(time.Hour)
	if err := st.RenewAPIKey(prefix, restored, false); !errors.Is(err, ErrAPIKeyExpiryState) || st.VerifyAPIKey(full) {
		t.Fatalf("ordinary renewal restored an expired key: %v", err)
	}
	if err := st.RenewAPIKey(prefix, restored, true); err != nil {
		t.Fatal(err)
	}
	if got, ok := st.ResolveAPIKey(full); !ok || !reflect.DeepEqual(before, got) {
		t.Fatalf("restored credential: %+v, valid=%t", got, ok)
	}
}

func TestAPIKeyRenewalSerializesWithRenewalAndRevocation(t *testing.T) {
	st := openAPIKeyStore(t)
	now := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	st.apiKeys.now = func() time.Time { return now }
	old := now.Add(time.Hour)
	createCredentialOwner(t, st, 7)
	full, err := st.CreateScopedAPIKeyWithExpiry("concurrent", 7, APIKeyScope{}, &old)
	if err != nil {
		t.Fatal(err)
	}
	prefix := auth.PrefixOf(full)
	short, long := old.Add(time.Hour), old.Add(2*time.Hour)
	shortResult := make(chan error, 1)
	go func() { shortResult <- st.RenewAPIKey(prefix, short, false) }()
	longErr := st.RenewAPIKey(prefix, long, false)
	shortErr := <-shortResult
	if longErr != nil || (shortErr != nil && !errors.Is(shortErr, ErrAPIKeyExpiryInvalid)) {
		t.Fatalf("concurrent renewals: short=%v long=%v", shortErr, longErr)
	}
	var row APIKey
	if err := st.DB().Where("prefix = ?", prefix).First(&row).Error; err != nil || row.ExpiresAt == nil || !row.ExpiresAt.Equal(long) {
		t.Fatalf("longer deadline lost: %v, %v", row.ExpiresAt, err)
	}
	go func() { shortResult <- st.RenewAPIKey(prefix, long.Add(time.Hour), false) }()
	revokeErr := st.RevokeAPIKey(prefix)
	renewErr := <-shortResult
	if revokeErr != nil || (renewErr != nil && !errors.Is(renewErr, ErrAPIKeyExpiryState)) {
		t.Fatalf("concurrent revocation: revoke=%v renew=%v", revokeErr, renewErr)
	}
	if err := st.RenewAPIKey(prefix, long.Add(2*time.Hour), true); !errors.Is(err, ErrAPIKeyExpiryState) || st.VerifyAPIKey(full) {
		t.Fatalf("revoked key was restored: %v", err)
	}
}
