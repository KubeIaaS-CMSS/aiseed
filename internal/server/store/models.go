package store

import (
	"errors"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/pkg/modelrepo"
)

// ---- models ----

func normalizeModelIdentity(m *Model) {
	m.Source = strings.ToLower(strings.TrimSpace(m.Source))
	m.SourceID = strings.TrimSpace(m.SourceID)
	m.Revision = strings.TrimSpace(m.Revision)
	if subfolder, err := modelrepo.NormalizeSubfolder(m.ArtifactSubfolder); err == nil {
		m.ArtifactSubfolder = subfolder
	}
}

func modelIdentityQuery(db *gorm.DB, m *Model) *gorm.DB {
	query := db.Where("lower(source) = ? AND lower(source_id) = ? AND revision = ? AND artifact_subfolder = ?", strings.ToLower(m.Source), strings.ToLower(m.SourceID), m.Revision, m.ArtifactSubfolder)
	return query.Where("tenant_id = ?", m.TenantID)
}

func (s *Store) normalizeModelTenant(m *Model) error {
	if m.TenantID != 0 {
		return nil
	}
	tenant, err := ensureDefaultTenant(s.db)
	if err != nil {
		return err
	}
	m.TenantID = tenant.ID
	return nil
}

// GetModelForTenant loads a model only inside the requested tenant.
func (s *Store) GetModelForTenant(id, tenantID uint) (*Model, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var m Model
	if err := s.reader().Where("id = ? AND tenant_id = ?", id, tenantID).First(&m).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &m, nil
}

// SetModelWeightBytes records the artifact size a catalog spec supplied for a
// model row that had none. The weight total is an acquisition fact the model
// row owns, and every later estimate reads it from there; the caller that knows
// both the row and the spec is the one that writes it, so the estimator itself
// stays a reader.
func (s *Store) SetModelWeightBytes(modelID uint, weightBytes int64) error {
	if modelID == 0 || weightBytes <= 0 {
		return nil
	}
	return s.db.Model(&Model{}).Where("id = ?", modelID).Update("weight_bytes", weightBytes).Error
}

// UpsertModel finds-or-creates a model by immutable artifact identity.
func (s *Store) UpsertModel(m *Model) (*Model, error) {
	normalizeModelIdentity(m)
	if err := s.normalizeModelTenant(m); err != nil {
		return nil, err
	}
	if _, err := modelrepo.NormalizeSubfolder(m.ArtifactSubfolder); err != nil {
		return nil, err
	}
	var existing Model
	err := modelIdentityQuery(s.db, m).First(&existing).Error
	if err == nil {
		// Update mutable metadata.
		if err := s.db.Model(&existing).Updates(map[string]any{
			"name": m.Name, "arch": m.Arch, "quant_label": m.QuantLabel,
			"weight_bytes": m.WeightBytes, "dtype": m.Dtype, "meta": m.Meta,
			"image_id": m.ImageID, "readme": m.README, "logo_path": m.LogoPath,
			"origin_created_at": m.OriginCreatedAt, "origin_updated_at": m.OriginUpdatedAt,
			"context_length": m.ContextLength, "precision": m.Precision,
		}).Error; err != nil {
			return nil, err
		}
		if err := s.db.First(&existing, existing.ID).Error; err != nil {
			return nil, err
		}
		return &existing, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	// Another registration can insert the same identity after the lookup.
	// Keep its metadata and reuse the committed artifact instead of surfacing
	// a unique-index error or overwriting the winner's fields.
	return s.FindOrCreateModel(m)
}

// UpdateModelMetadataForTenant only completes the registration that started
// the fetch. A rename, deletion or a newer write invalidates the snapshot.
func (s *Store) UpdateModelMetadataForTenant(m *Model) (*Model, error) {
	if m.TenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	result := modelIdentityQuery(s.db.Model(&Model{}), m).
		Where("id = ? AND updated_at = ?", m.ID, m.UpdatedAt).
		Select("Arch", "WeightBytes", "Dtype", "Meta", "README", "LogoPath", "OriginCreatedAt", "OriginUpdatedAt", "ContextLength", "Precision", "UpdatedAt").Updates(m)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, ErrNotFound
	}
	return s.GetModelForTenant(m.ID, m.TenantID)
}

// FindOrCreateModel registers an immutable artifact without changing metadata
// that an earlier registration already committed. Unlike UpsertModel, this
// remains read-only for the winning row under every concurrent lookup timing.
func (s *Store) FindOrCreateModel(m *Model) (*Model, error) {
	normalizeModelIdentity(m)
	if err := s.normalizeModelTenant(m); err != nil {
		return nil, err
	}
	if _, err := modelrepo.NormalizeSubfolder(m.ArtifactSubfolder); err != nil {
		return nil, err
	}
	result := s.db.Clauses(clause.OnConflict{DoNothing: true}).Create(m)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		var winner Model
		if err := modelIdentityQuery(s.db, m).First(&winner).Error; err != nil {
			return nil, err
		}
		return &winner, nil
	}
	return m, nil
}

// RegisterLocalModel creates or updates a local model and its registered file
// atomically. The filesystem path is never moved or copied.
func (s *Store) RegisterLocalModel(m *Model, ref FileRef, path string, sizeBytes int64) (*Model, *ModelFile, error) {
	normalizeModelIdentity(m)
	if err := s.normalizeModelTenant(m); err != nil {
		return nil, nil, err
	}
	ref = s.resolveRef(ref)
	storageID, nodeID := ref.StorageID, ref.NodeID
	var out Model
	var mf ModelFile
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var existing Model
		err := modelIdentityQuery(tx, m).First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if err := tx.Create(m).Error; err != nil {
				return err
			}
			out = *m
		} else if err != nil {
			return err
		} else {
			m.ID = existing.ID
			if err := tx.Model(&existing).Updates(map[string]any{
				"name": m.Name, "arch": m.Arch, "quant_label": m.QuantLabel,
				"weight_bytes": m.WeightBytes, "dtype": m.Dtype, "meta": m.Meta, "image_id": m.ImageID,
				"readme": m.README, "logo_path": m.LogoPath, "origin_created_at": m.OriginCreatedAt,
				"origin_updated_at": m.OriginUpdatedAt, "context_length": m.ContextLength, "precision": m.Precision,
			}).Error; err != nil {
				return err
			}
			out = existing
			if err := tx.First(&out, out.ID).Error; err != nil {
				return err
			}
		}
		ref := FileRef{ModelID: out.ID, StorageID: storageID, NodeID: nodeID}
		if err := checkSharedDirectoryDeletion(tx, ref); err != nil {
			return err
		}
		if err := sharedModelPathConflict(tx, ref, path); err != nil {
			return err
		}
		if err := tx.Where("model_id = ? AND storage_id = ? AND node_id = ?", out.ID, storageID, nodeID).First(&mf).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			mf = ModelFile{ModelID: out.ID, StorageID: storageID, NodeID: nodeID, Path: path, State: proto.MFRegistered, Acquisition: proto.ModelAcquireRegistered, SizeBytes: sizeBytes, Downloaded: sizeBytes}
			if err := tx.Create(&mf).Error; err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else {
			if mf.State == proto.MFDeleting {
				return ErrCacheDeletionPending
			}
			if err := tx.Model(&mf).Updates(map[string]any{"path": path, "state": proto.MFRegistered, "acquisition": proto.ModelAcquireRegistered, "size_bytes": sizeBytes, "downloaded": sizeBytes, "message": ""}).Error; err != nil {
				return err
			}
		}
		return syncModelFileQuotaTx(tx, &mf)
	})
	if err != nil {
		return nil, nil, err
	}
	s.Bus.PublishChange("model", uintKey(out.ID), "local_registered")
	s.publishModelFile(mf.ID, proto.MFRegistered)
	return &out, &mf, nil
}

// GetModel loads a model by id.
func (s *Store) GetModel(id uint) (*Model, error) {
	var m Model
	if err := s.db.First(&m, id).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	return &m, nil
}

// SetModelInferenceConfig persists the user-editable inference contract. The
// API layer validates and normalizes the JSON before calling this method; the
// store deliberately treats both arrays as opaque JSON values.
func (s *Store) SetModelInferenceConfig(id uint, operations, inputModalities string) (*Model, error) {
	result := s.db.Model(&Model{}).Where("id = ?", id).Updates(map[string]any{
		"operations": operations, "input_modalities": inputModalities,
	})
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, ErrNotFound
	}
	s.Bus.PublishChange("model", uintKey(id), "inference_config")
	return s.GetModel(id)
}

// ListModels returns models newest-first, optionally limited to repository IDs.
func (s *Store) ListModels(sourceIDs ...string) ([]Model, error) {
	query := s.reader()
	if len(sourceIDs) > 0 {
		ids := make([]string, len(sourceIDs))
		for i, id := range sourceIDs {
			ids[i] = strings.ToLower(strings.TrimSpace(id))
		}
		query = query.Where("lower(source_id) IN ?", ids)
	}
	var ms []Model
	err := query.Omit("meta").Order("id desc").Find(&ms).Error
	return ms, err
}

// ListModelsForTenant returns models owned by one tenant, newest first.
func (s *Store) ListModelsForTenant(tenantID uint, sourceIDs ...string) ([]Model, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	query := s.reader()
	query = query.Where("tenant_id = ?", tenantID)
	if len(sourceIDs) > 0 {
		ids := make([]string, len(sourceIDs))
		for i, id := range sourceIDs {
			ids[i] = strings.ToLower(strings.TrimSpace(id))
		}
		query = query.Where("lower(source_id) IN ?", ids)
	}
	var ms []Model
	// Meta is the repository's config.json verbatim. None of the list readers
	// (the model list DTO, the list snapshot, template artifact matching) use
	// it; the single-model path loads it when it is needed.
	err := query.Omit("meta").Order("id desc").Find(&ms).Error
	return ms, err
}

// FindModelBySourceID returns an already registered source for a model. When
// both registries contain the model, preferredSource wins deterministically.
func (s *Store) FindModelBySourceID(sourceID, preferredSource string) (*Model, error) {
	tenant, err := ensureDefaultTenant(s.db)
	if err != nil {
		return nil, err
	}
	return s.FindModelBySourceIDForTenant(tenant.ID, sourceID, preferredSource)
}

func (s *Store) FindModelBySourceIDForTenant(tenantID uint, sourceID, preferredSource string) (*Model, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	sourceID = strings.ToLower(strings.TrimSpace(sourceID))
	preferredSource = strings.ToLower(strings.TrimSpace(preferredSource))
	var model Model
	if preferredSource != "" {
		err := s.db.Where("tenant_id = ? AND lower(source_id) = ? AND lower(source) = ?", tenantID, sourceID, preferredSource).Order("id asc").First(&model).Error
		if err == nil {
			return &model, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}
	err := s.db.Where("tenant_id = ? AND lower(source_id) = ?", tenantID, sourceID).Order("id asc").First(&model).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &model, nil
}

// FindModelBySourceRevision resolves one immutable catalog weight source.
// Unlike FindModelBySourceID it never falls back to another provider or
// revision, because a deployment snapshot must preserve the selected source.
func (s *Store) FindModelBySourceRevision(sourceID, source, revision string) (*Model, error) {
	return s.FindModelArtifact(sourceID, source, revision, "")
}

func (s *Store) FindModelBySourceRevisionForTenant(tenantID uint, sourceID, source, revision string) (*Model, error) {
	return s.FindModelArtifactForTenant(tenantID, sourceID, source, revision, "")
}

// FindModelArtifact resolves one immutable repository artifact. Subfolder is
// part of identity because a complete repository and one sparsely materialized
// repository subtree have different bytes, cache contents and scheduling metadata.
func (s *Store) FindModelArtifact(sourceID, source, revision, subfolder string) (*Model, error) {
	tenant, err := ensureDefaultTenant(s.db)
	if err != nil {
		return nil, err
	}
	return s.FindModelArtifactForTenant(tenant.ID, sourceID, source, revision, subfolder)
}

func (s *Store) FindModelArtifactForTenant(tenantID uint, sourceID, source, revision, subfolder string) (*Model, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	identity := Model{Source: source, SourceID: sourceID, Revision: revision, ArtifactSubfolder: subfolder}
	normalizeModelIdentity(&identity)
	identity.TenantID = tenantID
	if _, err := modelrepo.NormalizeSubfolder(identity.ArtifactSubfolder); err != nil {
		return nil, err
	}
	var model Model
	err := modelIdentityQuery(s.db, &identity).First(&model).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &model, nil
}

// DeleteModel removes an unused model and its derived node/profile rows. A
// deployment keeps the model definition authoritative, even after it stops.
func (s *Store) DeleteModel(id uint) error {
	return s.DeleteModelWithStoppedDeployments(id, nil)
}
