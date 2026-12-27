package store

import (
	"errors"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/proto"
)

func (s *Store) ModelFilesForModelForTenant(modelID, tenantID uint) ([]ModelFile, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var mfs []ModelFile
	err := s.db.Where("model_id = ? AND model_id IN (SELECT id FROM models WHERE tenant_id = ?)", modelID, tenantID).Order("id asc").Find(&mfs).Error
	return mfs, err
}

// ModelFilesForModelOnNodesForTenant is the tenant-scoped variant used by
// placement pools narrowed to an explicit node set. The model ownership check
// is part of the query so a stale model ID cannot expose another tenant's
// cache rows.
func (s *Store) ModelFilesForModelOnNodesForTenant(modelID uint, nodeIDs []uint, tenantID uint) ([]ModelFile, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	if len(nodeIDs) == 0 {
		return nil, nil
	}
	var mfs []ModelFile
	err := s.db.Where("model_id = ? AND node_id IN ? AND model_id IN (SELECT id FROM models WHERE tenant_id = ?)", modelID, nodeIDs, tenantID).Order("id asc").Find(&mfs).Error
	return mfs, err
}

func (s *Store) ModelFilesForModelsForTenant(modelIDs []uint, nodeID, tenantID uint) ([]ModelFile, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	if len(modelIDs) == 0 {
		return nil, nil
	}
	query := s.reader().Where("model_files.model_id IN ? AND model_files.model_id IN (SELECT id FROM models WHERE tenant_id = ?)", modelIDs, tenantID)
	if nodeID != 0 {
		localStorages := s.reader().Model(&Storage{}).Select("id").Where("type = ?", proto.StorageLocal)
		query = query.Where("node_id IN ? OR storage_id IN (?)", []uint{0, nodeID}, localStorages)
	}
	var files []ModelFile
	err := query.Order("id asc").Find(&files).Error
	return files, err
}

func (s *Store) ModelFilesInStorageForTenant(storageID, tenantID uint) ([]ModelFile, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var mfs []ModelFile
	err := s.db.Where("storage_id = ? AND model_id IN (SELECT id FROM models WHERE tenant_id = ?)", storageID, tenantID).Order("id asc").Find(&mfs).Error
	return mfs, err
}

func (s *Store) SharedModelFileAtForTenant(storageID uint, relPath string, tenantID uint) (*ModelFile, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var mf ModelFile
	err := s.db.Where("model_files.storage_id = ? AND model_files.node_id = 0 AND model_files.path = ? AND model_files.model_id IN (SELECT id FROM models WHERE tenant_id = ?)", storageID, relPath, tenantID).First(&mf).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &mf, err
}

func (s *Store) ModelFileByIDForTenant(id, tenantID uint) (*ModelFile, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var mf ModelFile
	err := s.db.Where("model_files.id = ? AND model_files.model_id IN (SELECT id FROM models WHERE tenant_id = ?)", id, tenantID).First(&mf).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &mf, err
}

// ModelFileTenantID returns the durable owner of a model-file row without
// exposing the model or file contents. Controller recovery queues carry only
// an opaque file ID; resolving its owner through the parent model keeps the
// subsequent read and mutation tenant-scoped instead of using a global model
// lookup as an authorization fallback.
func (s *Store) ModelFileTenantID(id uint) (uint, error) {
	if id == 0 {
		return 0, ErrNotFound
	}
	var tenantID uint
	query := s.reader().Table("model_files").
		Select("models.tenant_id").
		Joins("JOIN models ON models.id = model_files.model_id").
		Where("model_files.id = ?", id).
		Scan(&tenantID)
	if query.Error != nil {
		return 0, query.Error
	}
	if query.RowsAffected == 0 {
		return 0, ErrNotFound
	}
	if tenantID == 0 {
		return 0, ErrTenantContextRequired
	}
	return tenantID, nil
}

// ModelTenantID returns the durable tenant owner for a model referenced by an
// internal event. It deliberately does not return an unassigned model as a
// default tenant; a zero owner is a malformed/legacy record that callers must
// quarantine rather than process with a broad scope.
func (s *Store) ModelTenantID(id uint) (uint, error) {
	if id == 0 {
		return 0, ErrNotFound
	}
	var tenantID uint
	query := s.reader().Model(&Model{}).Select("tenant_id").Where("id = ?", id).Scan(&tenantID)
	if query.Error != nil {
		return 0, query.Error
	}
	if query.RowsAffected == 0 {
		return 0, ErrNotFound
	}
	if tenantID == 0 {
		return 0, ErrTenantContextRequired
	}
	return tenantID, nil
}

func (s *Store) ModelFileAtForTenant(ref FileRef, tenantID uint) (*ModelFile, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	ref = s.resolveRef(ref)
	var mf ModelFile
	err := refQuery(s.db.Where("model_id IN (SELECT id FROM models WHERE tenant_id = ?)", tenantID), ref).First(&mf).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &mf, err
}
