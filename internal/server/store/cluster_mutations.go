package store

import (
	"errors"
	"time"

	"gorm.io/gorm"
)

func (s *Store) UpdateKubeClusterLeavingForTenant(c KubeCluster, leave KubeLeave, tenantID uint) (*KubeCluster, []StoppedInstance, error) {
	if tenantID == 0 {
		return nil, nil, ErrTenantContextRequired
	}
	return s.updateKubeClusterLeaving(c, leave, &tenantID)
}

func (s *Store) SetKubeClusterPoolsLeavingForTenant(uuid string, pools []KubeClusterPool, leave KubeLeave, tenantID uint) (*KubeCluster, []StoppedInstance, error) {
	if tenantID == 0 {
		return nil, nil, ErrTenantContextRequired
	}
	return s.setKubeClusterPoolsLeaving(uuid, pools, leave, &tenantID)
}

func (s *Store) UpdateSlurmClusterForTenant(c SlurmCluster, tenantID uint) (*SlurmCluster, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	return s.updateSlurmCluster(c, &tenantID)
}

func requireClusterManageTx(tx *gorm.DB, tenantID uint, kind string, id uint) error {
	ids, err := resourceIDsForTenantActionInDB(tx, tenantID, kind, GrantActionManage, id)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) RevokeKubeClusterForTenant(uuid string, tenantID uint) error {
	if tenantID == 0 {
		return ErrTenantContextRequired
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		var row KubeCluster
		if err := tx.Where("uuid = ?", uuid).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if err := requireClusterManageTx(tx, tenantID, ResourceTypeKubeCluster, row.ID); err != nil {
			return err
		}
		return tx.Model(&row).Where("revoked_at IS NULL").Update("revoked_at", time.Now().UTC()).Error
	})
}

func (s *Store) RevokeSlurmClusterForTenant(uuid string, tenantID uint) error {
	if tenantID == 0 {
		return ErrTenantContextRequired
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		var row SlurmCluster
		if err := tx.Where("uuid = ?", uuid).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if err := requireClusterManageTx(tx, tenantID, ResourceTypeSlurmCluster, row.ID); err != nil {
			return err
		}
		return tx.Model(&row).Where("revoked_at IS NULL").Update("revoked_at", time.Now().UTC()).Error
	})
}

func (s *Store) DeleteKubeClusterForTenant(uuid string, tenantID uint) error {
	if tenantID == 0 {
		return ErrTenantContextRequired
	}
	return s.deleteKubeCluster(uuid, &tenantID)
}

func (s *Store) DeleteSlurmClusterForTenant(uuid string, tenantID uint) error {
	if tenantID == 0 {
		return ErrTenantContextRequired
	}
	return s.deleteSlurmCluster(uuid, &tenantID)
}
