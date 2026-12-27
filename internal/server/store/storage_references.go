package store

import (
	"slices"

	"gorm.io/gorm"
)

// StorageModelReferences contains persisted sources and references; callers
// decide which models should survive storage removal.
type StorageModelReferences struct {
	ModelIDs      []uint
	OtherModelIDs []uint
	ModelUsers    []Deployment
	DirectUsers   StorageInUseError
}

func (s *Store) StorageModelReferences(storageID uint, excludedStates []string) (StorageModelReferences, error) {
	db := s.reader()
	var refs StorageModelReferences
	target := db.Model(&ModelFile{}).Where("storage_id = ?", storageID).Distinct("model_id")
	if err := target.Order("model_id").Pluck("model_id", &refs.ModelIDs).Error; err != nil {
		return refs, err
	}
	if len(refs.ModelIDs) > 0 {
		if err := storageModelsWithOtherSources(db, storageID, excludedStates).
			Where("id IN ?", refs.ModelIDs).Order("id").Pluck("id", &refs.OtherModelIDs).Error; err != nil {
			return refs, err
		}
		if err := db.Select("id", "model_id").Where("model_id IN ?", refs.ModelIDs).Find(&refs.ModelUsers).Error; err != nil {
			return refs, err
		}
	}
	var err error
	refs.DirectUsers, err = storageDirectUsers(db, storageID)
	return refs, err
}

// StorageModelReferencesForTenant applies the model and deployment ownership
// boundary before returning references used by a tenant-facing storage route.
// The underlying storage can be shared, but another tenant's model/deployment
// IDs must never appear in a response or deletion error.
func (s *Store) StorageModelReferencesForTenant(storageID, tenantID uint, excludedStates []string) (StorageModelReferences, error) {
	if tenantID == 0 {
		return StorageModelReferences{}, ErrTenantContextRequired
	}
	refs, err := s.StorageModelReferences(storageID, excludedStates)
	if err != nil {
		return refs, err
	}
	var owned []uint
	if err := s.reader().Model(&Model{}).Where("tenant_id = ? AND id IN ?", tenantID, refs.ModelIDs).Pluck("id", &owned).Error; err != nil {
		return refs, err
	}
	keep := make(map[uint]bool, len(owned))
	for _, id := range owned {
		keep[id] = true
	}
	refs.ModelIDs = filterModelIDs(refs.ModelIDs, keep)
	refs.OtherModelIDs = filterModelIDs(refs.OtherModelIDs, keep)
	if len(refs.ModelUsers) > 0 {
		ids := make([]uint, 0, len(refs.ModelUsers))
		for _, dep := range refs.ModelUsers {
			ids = append(ids, dep.ID)
		}
		var ownedDeps []uint
		if err := s.reader().Model(&Deployment{}).Where("tenant_id = ? AND id IN ?", tenantID, ids).Pluck("id", &ownedDeps).Error; err != nil {
			return refs, err
		}
		depKeep := make(map[uint]bool, len(ownedDeps))
		for _, id := range ownedDeps {
			depKeep[id] = true
		}
		refs.ModelUsers = slices.DeleteFunc(refs.ModelUsers, func(dep Deployment) bool { return !depKeep[dep.ID] })
	}
	users, err := s.StorageUsersForTenant(storageID, tenantID, excludedStates)
	if err != nil {
		return refs, err
	}
	refs.DirectUsers = users
	return refs, nil
}

func filterModelIDs(ids []uint, keep map[uint]bool) []uint {
	return slices.DeleteFunc(ids, func(id uint) bool { return !keep[id] })
}

// StorageUsers reads only service references, without collecting every model
// on the storage. The caller supplies the same source-state policy as deletion.
func (s *Store) StorageUsers(storageID uint, excludedStates []string) (StorageInUseError, error) {
	db := s.reader()
	users, err := storageDirectUsers(db, storageID)
	if err != nil {
		return users, err
	}
	target := db.Model(&ModelFile{}).Select("1").
		Where("model_id = deployments.model_id AND storage_id = ?", storageID)
	other := storageModelsWithOtherSources(db, storageID, excludedStates).
		Select("1").Where("models.id = deployments.model_id")
	var modelUsers []uint
	if err := db.Model(&Deployment{}).Where("EXISTS (?) AND NOT EXISTS (?)", target, other).
		Pluck("id", &modelUsers).Error; err != nil {
		return users, err
	}
	users.DeploymentIDs = sortedUnique(append(users.DeploymentIDs, modelUsers...))
	return users, nil
}

// StorageUsersForTenant is the tenant-scoped form used by storage detail and
// deletion routes. It filters both deployment references and direct instance
// readers before returning IDs to the caller.
func (s *Store) StorageUsersForTenant(storageID, tenantID uint, excludedStates []string) (StorageInUseError, error) {
	if tenantID == 0 {
		return StorageInUseError{}, ErrTenantContextRequired
	}
	users, err := s.StorageUsers(storageID, excludedStates)
	if err != nil {
		return users, err
	}
	if len(users.DeploymentIDs) > 0 {
		var allowed []uint
		if err := s.reader().Model(&Deployment{}).Where("tenant_id = ? AND id IN ?", tenantID, users.DeploymentIDs).Pluck("id", &allowed).Error; err != nil {
			return users, err
		}
		users.DeploymentIDs = allowed
	}
	if len(users.InstanceUUIDs) > 0 {
		var allowed []string
		if err := s.reader().Table("instances").
			Joins("JOIN deployments ON deployments.id = instances.deployment_id").
			Where("deployments.tenant_id = ? AND instances.uuid IN ?", tenantID, users.InstanceUUIDs).
			Order("instances.uuid").Pluck("instances.uuid", &allowed).Error; err != nil {
			return users, err
		}
		users.InstanceUUIDs = allowed
	}
	return users, nil
}

func storageModelsWithOtherSources(db *gorm.DB, storageID uint, excludedStates []string) *gorm.DB {
	other := db.Model(&ModelFile{}).Select("1").
		Where("model_id = models.id").
		Where("COALESCE(state, '') NOT IN ?", excludedStates).Session(&gorm.Session{})
	// Two index ranges skip the target storage's per-node replicas entirely.
	return db.Model(&Model{}).Where("EXISTS (?) OR EXISTS (?)",
		other.Where("storage_id < ?", storageID), other.Where("storage_id > ?", storageID))
}

func storageDirectUsers(db *gorm.DB, storageID uint) (StorageInUseError, error) {
	var users StorageInUseError
	var readers []struct {
		DeploymentID uint
		UUID         string
	}
	if err := db.Table("instance_model_files").
		Joins("JOIN instances ON instances.id = instance_model_files.instance_id").
		Joins("JOIN model_files ON model_files.id = instance_model_files.model_file_id").
		Where("model_files.storage_id = ?", storageID).
		Distinct("instances.deployment_id", "instances.uuid").
		Order("instances.deployment_id, instances.uuid").Scan(&readers).Error; err != nil {
		return users, err
	}
	for _, reader := range readers {
		users.DeploymentIDs = append(users.DeploymentIDs, reader.DeploymentID)
		users.InstanceUUIDs = append(users.InstanceUUIDs, reader.UUID)
	}
	var err error
	users.DeploymentIDs, err = deploymentsUsingStorage(db, storageID, users.DeploymentIDs)
	slices.Sort(users.InstanceUUIDs)
	users.InstanceUUIDs = slices.Compact(users.InstanceUUIDs)
	return users, err
}
