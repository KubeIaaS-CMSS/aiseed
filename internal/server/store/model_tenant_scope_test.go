package store

import "testing"

func TestUnassignedModelIsNotAdoptedByDefaultTenant(t *testing.T) {
	st := newTestStore(t)
	var tenant Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&tenant).Error; err != nil {
		t.Fatal(err)
	}

	legacy := &Model{Source: "huggingface", SourceID: "org/model", Name: "legacy"}
	if err := st.DB().Create(legacy).Error; err != nil {
		t.Fatal(err)
	}
	created, err := st.UpsertModel(&Model{TenantID: tenant.ID, Source: legacy.Source, SourceID: legacy.SourceID, Name: "new"})
	if err != nil {
		t.Fatal(err)
	}
	if created.ID == legacy.ID || created.TenantID != tenant.ID {
		t.Fatalf("default tenant adopted unassigned model: created=%+v legacy=%+v", created, legacy)
	}
	if got, err := st.GetModelForTenant(legacy.ID, tenant.ID); err != ErrNotFound || got != nil {
		t.Fatalf("unassigned model visible to default tenant: got=%+v err=%v", got, err)
	}
}

func TestModelFileTenantIDResolvesOwnerThroughParentModel(t *testing.T) {
	st := newTestStore(t)
	var tenant Tenant
	if err := st.DB().Where("slug = ?", defaultTenantSlug).First(&tenant).Error; err != nil {
		t.Fatal(err)
	}
	model := &Model{TenantID: tenant.ID, Source: "local", SourceID: "owned/model", Name: "owned"}
	if err := st.DB().Create(model).Error; err != nil {
		t.Fatal(err)
	}
	file := &ModelFile{ModelID: model.ID, StorageID: 1, NodeID: 0, Path: "owned"}
	if err := st.DB().Create(file).Error; err != nil {
		t.Fatal(err)
	}
	got, err := st.ModelFileTenantID(file.ID)
	if err != nil || got != tenant.ID {
		t.Fatalf("tenant id = %d, err=%v, want %d", got, err, tenant.ID)
	}
	if _, err := st.ModelFileTenantID(file.ID + 999999); err != ErrNotFound {
		t.Fatalf("missing model file err=%v, want ErrNotFound", err)
	}
	got, err = st.ModelTenantID(model.ID)
	if err != nil || got != tenant.ID {
		t.Fatalf("model tenant id = %d, err=%v, want %d", got, err, tenant.ID)
	}
}
