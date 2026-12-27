package app

import (
	"errors"
	"time"

	"aiseed.ai/aiseed/internal/server/batch"
	"aiseed.ai/aiseed/internal/server/store"
)

// batchRepo gives the batch service its files and batches over the store.
type batchRepo struct {
	st *store.Store
}

func (r batchRepo) owner(o batch.Owner) store.BatchOwnerFilter {
	if o.All {
		return store.BatchOwnerFilter{TenantID: o.TenantID}
	}
	id := o.UserID
	filter := store.BatchOwnerFilter{TenantID: o.TenantID, UserID: &id}
	if id == 0 {
		keyID := o.APIKeyID
		filter.APIKeyID = &keyID
	}
	return filter
}

func batchErr(err error) error {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return batch.ErrNotFound
	case errors.Is(err, store.ErrBatchFileInUse):
		return batch.ErrFileInUse
	case errors.Is(err, store.ErrBatchTerminal):
		return batch.ErrTerminal
	case errors.Is(err, store.ErrPriorityClassGone):
		return batch.ErrPriorityClassGone
	}
	return err
}

func fileRow(f batch.File) *store.BatchFile {
	return &store.BatchFile{ID: f.ID, TenantID: f.TenantID, UserID: f.UserID, APIKeyID: f.APIKeyID, Purpose: f.Purpose, Filename: f.Filename,
		Bytes: f.Bytes, Lines: f.Lines, Endpoint: f.Endpoint, CreatedAt: f.CreatedAt}
}

func fileOf(f store.BatchFile) batch.File {
	return batch.File{ID: f.ID, TenantID: f.TenantID, UserID: f.UserID, APIKeyID: f.APIKeyID, Purpose: f.Purpose, Filename: f.Filename,
		Bytes: f.Bytes, Lines: f.Lines, Endpoint: f.Endpoint, CreatedAt: f.CreatedAt}
}

func batchOf(b store.Batch, metadata map[string]string) batch.Batch {
	return batch.Batch{
		ID: b.ID, TenantID: b.TenantID, UserID: b.UserID, APIKeyID: b.APIKeyID, Endpoint: b.Endpoint, InputFileID: b.InputFileID,
		OutputFileID: b.OutputFileID, ErrorFileID: b.ErrorFileID, CompletionWindow: b.CompletionWindow, Model: b.ModelOverride, PriorityClass: b.PriorityClass, Status: b.Status,
		ErrorCode: b.ErrorCode, ErrorMessage: b.ErrorMessage, Total: b.Total, Completed: b.Completed, Failed: b.Failed,
		CheckpointOffset: b.CheckpointOffset, Metadata: metadata, CreatedAt: b.CreatedAt, ExpiresAt: b.ExpiresAt,
		InProgressAt: b.InProgressAt, FinalizingAt: b.FinalizingAt, CompletedAt: b.CompletedAt, FailedAt: b.FailedAt,
		ExpiredAt: b.ExpiredAt, CancellingAt: b.CancellingAt, CancelledAt: b.CancelledAt,
	}
}

// batchesOf converts rows, reading their metadata in one query.
func (r batchRepo) batchesOf(tenantID uint, rows []store.Batch) ([]batch.Batch, error) {
	ids := make([]string, len(rows))
	for i, b := range rows {
		ids[i] = b.ID
	}
	meta, err := r.st.BatchMetadataOf(tenantID, ids)
	if err != nil {
		return nil, err
	}
	out := make([]batch.Batch, len(rows))
	for i, b := range rows {
		out[i] = batchOf(b, meta[b.ID])
	}
	return out, nil
}

func (r batchRepo) CreateFile(f batch.File) error { return r.st.CreateBatchFile(fileRow(f)) }

func (r batchRepo) GetFileForTenant(tenantID uint, id string) (batch.File, error) {
	f, err := r.st.GetBatchFileForTenant(id, tenantID)
	if err != nil {
		return batch.File{}, batchErr(err)
	}
	return fileOf(*f), nil
}

func (r batchRepo) ListFiles(o batch.Owner, purpose, after string, limit int) ([]batch.File, error) {
	rows, err := r.st.ListBatchFiles(r.owner(o), purpose, after, limit)
	out := make([]batch.File, len(rows))
	for i, f := range rows {
		out[i] = fileOf(f)
	}
	return out, err
}

func (r batchRepo) DeleteFileForTenant(tenantID uint, id string) error {
	return batchErr(r.st.DeleteBatchFileForTenant(id, tenantID))
}

func (r batchRepo) CreateBatch(b batch.Batch) error {
	return batchErr(r.st.CreateBatch(&store.Batch{
		ID: b.ID, TenantID: b.TenantID, UserID: b.UserID, APIKeyID: b.APIKeyID, Endpoint: b.Endpoint, InputFileID: b.InputFileID,
		CompletionWindow: b.CompletionWindow, ModelOverride: b.Model, PriorityClass: b.PriorityClass, Status: b.Status, Total: b.Total, CreatedAt: b.CreatedAt, ExpiresAt: b.ExpiresAt,
	}, b.Metadata))
}

func (r batchRepo) GetBatchForTenant(tenantID uint, id string) (batch.Batch, error) {
	row, err := r.st.GetBatchForTenant(id, tenantID)
	if err != nil {
		return batch.Batch{}, batchErr(err)
	}
	out, err := r.batchesOf(tenantID, []store.Batch{*row})
	if err != nil {
		return batch.Batch{}, err
	}
	return out[0], nil
}

func (r batchRepo) ListBatchesAfter(o batch.Owner, after string, limit int) ([]batch.Batch, error) {
	rows, err := r.st.ListBatchesAfter(r.owner(o), after, limit)
	if err != nil {
		return nil, err
	}
	return r.batchesOf(o.TenantID, rows)
}

func (r batchRepo) ListBatchesPage(o batch.Owner, statuses []string, offset, limit int) ([]batch.Batch, int, error) {
	rows, total, err := r.st.ListBatchesPage(r.owner(o), statuses, offset, limit)
	if err != nil {
		return nil, 0, err
	}
	out, err := r.batchesOf(o.TenantID, rows)
	return out, total, err
}

func (r batchRepo) CountByStatus(o batch.Owner, statuses []string) (map[string]int, error) {
	return r.st.CountBatchesByStatus(r.owner(o), statuses)
}

func (r batchRepo) Unfinished() ([]batch.Batch, error) {
	rows, err := r.st.UnfinishedBatches()
	if err != nil {
		return nil, err
	}
	// The executor reloads each job by tenant before starting it.
	out := make([]batch.Batch, len(rows))
	for i, b := range rows {
		out[i] = batchOf(b, nil)
	}
	return out, nil
}

func (r batchRepo) StartForTenant(tenantID uint, id string, at time.Time) (bool, error) {
	return r.st.StartBatchForTenant(id, tenantID, at)
}

func (r batchRepo) SaveProgressForTenant(tenantID uint, id string, p batch.Progress) error {
	return r.st.SaveBatchProgressForTenant(id, tenantID, store.BatchProgress{Completed: p.Completed, Failed: p.Failed, Offset: p.Offset})
}

func (r batchRepo) RequestCancelForTenant(tenantID uint, id string, at time.Time) (batch.Batch, error) {
	row, err := r.st.RequestBatchCancelForTenant(id, tenantID, at)
	if row == nil {
		return batch.Batch{}, batchErr(err)
	}
	out, merr := r.batchesOf(tenantID, []store.Batch{*row})
	if merr != nil {
		return batch.Batch{}, merr
	}
	return out[0], batchErr(err)
}

func (r batchRepo) BeginFinalizeForTenant(tenantID uint, id string, at time.Time) error {
	return r.st.BeginBatchFinalizeForTenant(id, tenantID, at)
}

func (r batchRepo) FinishForTenant(tenantID uint, id string, f batch.Finish) error {
	fin := store.BatchFinish{Status: f.Status, At: f.At, Completed: f.Completed, Failed: f.Failed, ErrorCode: f.ErrorCode, ErrorMessage: f.ErrorMessage}
	if f.Output != nil {
		fin.Output = fileRow(*f.Output)
	}
	if f.Error != nil {
		fin.Error = fileRow(*f.Error)
	}
	return batchErr(r.st.FinishBatchForTenant(id, tenantID, fin))
}

func (r batchRepo) DeleteOutputsBefore(cutoff time.Time) ([]string, error) {
	return r.st.DeleteBatchOutputsBefore(cutoff)
}
