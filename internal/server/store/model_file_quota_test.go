package store

import (
	"errors"
	"testing"

	"aiseed.ai/aiseed/internal/proto"
)

func TestModelFileStorageQuotaTracksTransfersAndRejectsOverflow(t *testing.T) {
	st := newTestStore(t)
	tenant := testTenantID(t, st)
	if err := st.SetTenantQuota(tenant, QuotaModelStorageBytes, 100, 1); err != nil {
		t.Fatal(err)
	}
	model, err := st.UpsertModel(&Model{TenantID: tenant, Source: "local", SourceID: "quota-model", Revision: "main", Name: "quota-model"})
	if err != nil {
		t.Fatal(err)
	}
	file, err := st.UpsertModelFile(&ModelFile{ModelID: model.ID, State: proto.MFPending, Path: "/models/quota", SizeBytes: 80})
	if err != nil {
		t.Fatal(err)
	}
	_, usage, err := st.TenantQuota(tenant, QuotaModelStorageBytes)
	if err != nil || usage.Reserved != 80 || usage.Running != 0 {
		t.Fatalf("pending model storage usage=%+v err=%v", usage, err)
	}
	if err := st.SetModelFileState(file.ID, proto.MFPresent, ""); err != nil {
		t.Fatal(err)
	}
	_, usage, err = st.TenantQuota(tenant, QuotaModelStorageBytes)
	if err != nil || usage.Reserved != 0 || usage.Running != 80 {
		t.Fatalf("present model storage usage=%+v err=%v", usage, err)
	}
	model2, err := st.UpsertModel(&Model{TenantID: tenant, Source: "local", SourceID: "quota-model-2", Revision: "main", Name: "quota-model-2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertModelFile(&ModelFile{ModelID: model2.ID, StorageID: file.StorageID, NodeID: file.NodeID, State: proto.MFPresent, Path: "/models/quota-2", SizeBytes: 30}); err == nil {
		t.Fatal("model storage quota accepted an overflow")
	} else {
		var exceeded *QuotaExceededError
		if !errors.As(err, &exceeded) || exceeded.Dimension != QuotaModelStorageBytes {
			t.Fatalf("overflow error=%v", err)
		}
	}
	if err := st.DeleteModelFileRow(file.ID); err != nil {
		t.Fatal(err)
	}
	_, usage, err = st.TenantQuota(tenant, QuotaModelStorageBytes)
	if err != nil || usage.Reserved != 0 || usage.Running != 0 {
		t.Fatalf("deleted model storage usage=%+v err=%v", usage, err)
	}
}

func TestModelFileStorageQuotaRejectsAcquisitionBeforePublishingIntent(t *testing.T) {
	f := newStorageFixture(t)
	model, err := f.st.UpsertModel(&Model{TenantID: f.tenant, Source: "local", SourceID: "quota-acquire", Name: "quota-acquire", WeightBytes: 40})
	if err != nil {
		t.Fatal(err)
	}
	local := FileRef{ModelID: model.ID, StorageID: f.local.ID, NodeID: f.n1.ID}
	shared := FileRef{ModelID: model.ID, StorageID: f.nfs.ID}
	if err := f.st.SetTenantQuota(f.tenant, QuotaModelStorageBytes, 30, 1); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		ref  FileRef
		run  func() (*ModelFile, error)
	}{
		{"download", local, func() (*ModelFile, error) { return f.st.PrepareModelDownload(local, "models/download") }},
		{"copy", local, func() (*ModelFile, error) { return f.st.PrepareModelCopy(local, "models/copy") }},
		{"peer", local, func() (*ModelFile, error) { return f.st.PrepareModelPeerSync(local, "models/peer") }},
		{"automatic", local, func() (*ModelFile, error) { return f.st.EnsureModelAcquisition(local, "models/automatic", 0) }},
		{"shared", shared, func() (*ModelFile, error) {
			return f.st.PrepareSharedModelDownload(shared, "models/shared", f.n1.ID, 0, nil)
		}},
		{"register", local, func() (*ModelFile, error) { return f.st.RegisterModelFile(local, "models/register", 40) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.run()
			var exceeded *QuotaExceededError
			if !errors.As(err, &exceeded) || exceeded.Dimension != QuotaModelStorageBytes || exceeded.Request != 40 {
				t.Fatalf("admission error = %v, want quota exceeded for 40 bytes", err)
			}
			if row, err := f.st.ModelFileAt(tc.ref); !errors.Is(err, ErrNotFound) {
				t.Fatalf("rejected intent persisted: %+v, err=%v", row, err)
			}
		})
	}
}

func TestModelFileStorageQuotaSettlesParentDeletion(t *testing.T) {
	st := newTestStore(t)
	tenant := testTenantID(t, st)
	if err := st.SetTenantQuota(tenant, QuotaModelStorageBytes, 100, 1); err != nil {
		t.Fatal(err)
	}
	model, err := st.UpsertModel(&Model{TenantID: tenant, Source: "local", SourceID: "quota-parent", Name: "quota-parent"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertModelFile(&ModelFile{ModelID: model.ID, State: proto.MFPresent, SizeBytes: 60, Path: "/models/parent"}); err != nil {
		t.Fatal(err)
	}
	_, usage, err := st.TenantQuota(tenant, QuotaModelStorageBytes)
	if err != nil || usage.Running != 60 {
		t.Fatalf("before parent deletion usage=%+v err=%v", usage, err)
	}
	if err := st.DeleteModelForTenant(model.ID, tenant); err != nil {
		t.Fatal(err)
	}
	_, usage, err = st.TenantQuota(tenant, QuotaModelStorageBytes)
	if err != nil || usage.Running != 0 || usage.Reserved != 0 {
		t.Fatalf("parent deletion leaked model storage usage=%+v err=%v", usage, err)
	}
}

func TestModelFileStorageQuotaRejectsPeerSizeIncrease(t *testing.T) {
	f := newStorageFixture(t)
	model, err := f.st.UpsertModel(&Model{TenantID: f.tenant, Source: "local", SourceID: "quota-peer", Name: "quota-peer", WeightBytes: 15})
	if err != nil {
		t.Fatal(err)
	}
	ref := FileRef{ModelID: model.ID, StorageID: f.local.ID, NodeID: f.n1.ID}
	if err := f.st.SetTenantQuota(f.tenant, QuotaModelStorageBytes, 30, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.PrepareModelPeerSync(ref, "models/peer"); err != nil {
		t.Fatal(err)
	}
	var exceeded *QuotaExceededError
	if err := f.st.BeginModelSync(ref, f.n2.ID, "oversized", 40); !errors.As(err, &exceeded) || exceeded.Used != 15 || exceeded.Request != 25 {
		t.Fatalf("peer admission error=%v, want 25 additional bytes with 15 reserved", err)
	}
	file, err := f.st.ModelFileAt(ref)
	if err != nil || file.State != proto.MFPending || file.TransferID != "" {
		t.Fatalf("rejected peer transfer changed intent: %+v, err=%v", file, err)
	}
	_, usage, err := f.st.TenantQuota(f.tenant, QuotaModelStorageBytes)
	if err != nil || usage.Reserved != 15 || usage.Running != 0 {
		t.Fatalf("peer storage usage=%+v err=%v", usage, err)
	}
}

func TestModelFileStorageQuotaBackfillsExistingCopiesWhenEnabled(t *testing.T) {
	f := newStorageFixture(t)
	first := FileRef{ModelID: f.model.ID, StorageID: f.local.ID, NodeID: f.n1.ID}
	second := FileRef{ModelID: f.model.ID, StorageID: f.local.ID, NodeID: f.n2.ID}
	if _, err := f.st.RegisterModelFile(first, "/models/existing", 20); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetTenantQuota(f.tenant, QuotaModelStorageBytes, 25, 1); err != nil {
		t.Fatal(err)
	}
	_, usage, err := f.st.TenantQuota(f.tenant, QuotaModelStorageBytes)
	if err != nil || usage.Running != 20 {
		t.Fatalf("existing storage usage=%+v err=%v", usage, err)
	}
	var exceeded *QuotaExceededError
	if _, err := f.st.PrepareModelDownload(second, "models/new"); !errors.As(err, &exceeded) || exceeded.Used != 20 {
		t.Fatalf("download after enabling the limit got %v, want existing 20 bytes charged", err)
	}
}

func TestModelFileStorageQuotaDoesNotAdmitUnknownSize(t *testing.T) {
	f := newStorageFixture(t)
	model, err := f.st.UpsertModel(&Model{Source: "huggingface", SourceID: "org/unknown-size"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetTenantQuota(model.TenantID, QuotaModelStorageBytes, 40, 1); err != nil {
		t.Fatal(err)
	}
	ref := FileRef{ModelID: model.ID, StorageID: f.local.ID, NodeID: f.n1.ID}
	if _, err := f.st.PrepareModelDownload(ref, "models/unknown"); !errors.Is(err, ErrModelFileQuotaSizeUnknown) {
		t.Fatalf("unknown size got %v", err)
	}
	if row, err := f.st.ModelFileAt(ref); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown-size intent persisted: %+v, err=%v", row, err)
	}
}
