package store

import (
	"errors"
	"testing"
)

func TestProviderTenantScopeHidesAccountsAndInstances(t *testing.T) {
	st := newTestStore(t)
	var first Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&first).Error; err != nil {
		t.Fatal(err)
	}
	second := Tenant{Slug: "provider-second", Name: "Second", Status: TenantStatusActive}
	if err := st.DB().Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	one, err := st.CreateProvider(&Provider{TenantID: first.ID, Name: "same-name", Kind: "runpod", CredsCipher: "a"})
	if err != nil {
		t.Fatal(err)
	}
	two, err := st.CreateProvider(&Provider{TenantID: second.ID, Name: "same-name", Kind: "runpod", CredsCipher: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetProviderForTenant(two.ID, first.ID); err != ErrNotFound {
		t.Fatalf("cross-tenant provider read = %v, want not found", err)
	}
	if rows, err := st.ListProvidersForTenant(first.ID); err != nil || len(rows) != 1 || rows[0].ID != one.ID {
		t.Fatalf("first providers=%+v err=%v", rows, err)
	}
	if rows, err := st.ListProvidersForTenant(second.ID); err != nil || len(rows) != 1 || rows[0].ID != two.ID {
		t.Fatalf("second providers=%+v err=%v", rows, err)
	}
	if err := st.UpsertProviderInstance(&ProviderInstance{ProviderID: two.ID, ExternalID: "same-instance", Name: "B"}); err != nil {
		t.Fatal(err)
	}
	if rows, err := st.ProviderInstancesForTenant(one.ID, first.ID); err != nil || len(rows) != 0 {
		t.Fatalf("first instances=%+v err=%v", rows, err)
	}
	if row, err := st.ProviderInstanceByExternalIDForTenant(two.ID, first.ID, "same-instance"); err != nil || row != nil {
		t.Fatalf("cross-tenant instance=%+v err=%v", row, err)
	}
}

func TestProviderTenantInitializationRejectsUnassignedCredentials(t *testing.T) {
	st := newTestStore(t)
	var first Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&first).Error; err != nil {
		t.Fatal(err)
	}
	p, err := st.CreateProvider(&Provider{TenantID: first.ID, Name: "legacy", Kind: "runpod", CredsCipher: "cipher"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Model(&Provider{}).Where("id = ?", p.ID).Update("tenant_id", 0).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateProviderTenantScope(st.DB()); !errors.Is(err, ErrTenantContextRequired) {
		t.Fatalf("unassigned provider accepted: %v", err)
	}
	got, err := st.GetProvider(p.ID)
	if err != nil || got.TenantID != 0 {
		t.Fatalf("unassigned provider was adopted: %+v err=%v", got, err)
	}
	if _, err := st.GetProviderForTenant(p.ID, first.ID); err != ErrNotFound {
		t.Fatalf("unassigned provider visible to default tenant: %v", err)
	}
	rows, err := st.ListProvidersForTenant(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ID == p.ID {
			t.Fatalf("unassigned provider listed for default tenant: %+v", row)
		}
	}
}
