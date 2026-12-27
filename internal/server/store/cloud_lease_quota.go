package store

import (
	"errors"
	"time"

	"gorm.io/gorm"

	cloudstore "aiseed.ai/aiseed/internal/server/store/zstack/cloud"
)

func migrateCloudLeaseOwner(db *gorm.DB) error {
	m := db.Migrator()
	lease := &cloudstore.CloudResourceLease{}
	if !m.HasTable(lease) {
		return errors.New("missing cloud resource lease table")
	}
	if !m.HasColumn(lease, "DeploymentID") {
		if err := m.AddColumn(lease, "DeploymentID"); err != nil {
			return err
		}
	}
	if !m.HasIndex(lease, "DeploymentID") {
		return m.CreateIndex(lease, "DeploymentID")
	}
	return nil
}

// Pending and releasing devices are still occupied. The deployment already
// accounts for planned GPUs, so a lease only adds usage above that footprint.
func deploymentCloudCardsTx(tx *gorm.DB, d *Deployment) (int64, error) {
	var cards int64
	err := tx.Model(&cloudstore.CloudResourceLease{}).Where("deployment_id = ? AND tenant_id = ? AND resource_type = ? AND state <> ?", d.ID, d.TenantID, "gpu", cloudstore.CloudLeaseReleased).Select("COALESCE(SUM(amount),0)").Scan(&cards).Error
	return cards, err
}

// ReserveCloudGPU records the external operation and checks quota before the
// provider is called. A failed admission must not leave a pending operation.
func (s *Store) ReserveCloudGPU(lease *cloudstore.CloudResourceLease, gpuIndex int) (*cloudstore.CloudResourceLease, error) {
	if lease.DeploymentID == 0 || lease.TenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var out *cloudstore.CloudResourceLease
	err := s.db.Transaction(func(tx *gorm.DB) error {
		scoped := &Store{db: tx}
		dep, err := scoped.GetDeploymentForTenant(lease.DeploymentID, lease.TenantID)
		if err != nil {
			return err
		}
		if dep.State == DeployDeleting {
			return ErrStateChanged
		}
		tenant, err := lockQuotaTenant(tx, lease.TenantID)
		if err != nil {
			return err
		}
		if tenant.Status != TenantStatusActive {
			return ErrTenantSuspended
		}
		node, err := scoped.NodeWithGPUsForTenant(lease.NodeUUID, dep.TenantID, GrantActionUse)
		if err != nil {
			return err
		}
		if _, ok := node.GPUByIndex(gpuIndex); !ok {
			return ErrNotFound
		}
		out, err = scoped.CloudLedger().CreateCloudResourceLease(lease)
		if err != nil {
			return err
		}
		if !out.IsReservationPending() && out.State != cloudstore.CloudLeaseReserved {
			return cloudstore.ErrCloudConflict
		}
		return reserveDeploymentQuotaTx(tx, dep)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// FinishCloudGPU records a confirmed release or removes a definitively
// rejected request. Never commit the terminal marker without its quota change.
func (s *Store) FinishCloudGPU(lease cloudstore.CloudResourceLease, rejected bool, code string) error {
	if lease.TenantID == 0 {
		return ErrTenantContextRequired
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		scoped := &Store{db: tx}
		ledger := scoped.CloudLedger()
		current, err := ledger.CloudResourceLeaseByID(lease.ID)
		if err != nil {
			return err
		}
		if current.TenantID != lease.TenantID || current.DeploymentID != lease.DeploymentID || current.OperationID != lease.OperationID {
			return cloudstore.ErrCloudConflict
		}
		if current.State == cloudstore.CloudLeaseReleased {
			return nil
		}
		if rejected {
			err = ledger.DeletePendingCloudResourceLease(lease.ID)
		} else {
			err = ledger.SetCloudResourceLeaseState(lease.ID, cloudstore.CloudLeaseReleased, code)
		}
		if err != nil {
			return err
		}
		if lease.DeploymentID == 0 {
			return releaseTenantReservationsTx(tx, lease.TenantID, "cloud_lease", lease.ID, time.Now().UTC())
		}
		dep, err := scoped.GetDeploymentForTenant(lease.DeploymentID, lease.TenantID)
		if err != nil {
			return err
		}
		return reserveDeploymentQuotaTx(tx, dep)
	})
}

// ConfirmCloudGPUReservation revalidates durable ownership and current grants
// in the transaction that confirms an interrupted provider reservation. A read
// of a disabled GPU alone cannot restore a revoked tenant's reservation.
func (s *Store) ConfirmCloudGPUReservation(lease cloudstore.CloudResourceLease) error {
	if lease.TenantID == 0 {
		return ErrTenantContextRequired
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		scoped := &Store{db: tx}
		current, err := scoped.CloudLedger().CloudResourceLeaseByID(lease.ID)
		if err != nil {
			return err
		}
		if current.TenantID != lease.TenantID || current.DeploymentID != lease.DeploymentID || current.ProviderID != lease.ProviderID || current.CloudHostID != lease.CloudHostID || current.NodeUUID != lease.NodeUUID || current.InstanceUUID != lease.InstanceUUID || current.OperationID != lease.OperationID || current.ResourceType != lease.ResourceType || current.ResourceID != lease.ResourceID || current.Amount != lease.Amount || current.Unit != lease.Unit {
			return cloudstore.ErrCloudConflict
		}
		if !current.IsReservationPending() && current.State != cloudstore.CloudLeaseReserved {
			return cloudstore.ErrCloudConflict
		}
		tenant, err := lockQuotaTenant(tx, current.TenantID)
		if err != nil {
			return err
		}
		if tenant.Status != TenantStatusActive {
			return ErrTenantSuspended
		}
		if current.DeploymentID != 0 {
			dep, err := scoped.GetDeploymentForTenant(current.DeploymentID, current.TenantID)
			if err != nil {
				return err
			}
			if dep.State == DeployDeleting {
				return ErrStateChanged
			}
			if _, err := scoped.NodeWithGPUsForTenant(current.NodeUUID, current.TenantID, GrantActionUse); err != nil {
				return err
			}
			host, err := scoped.CloudLedger().CloudHostByNodeUUID(current.NodeUUID)
			if err != nil {
				return err
			}
			if host.ID != current.CloudHostID || host.ProviderID != current.ProviderID {
				return cloudstore.ErrCloudConflict
			}
			if err := reserveDeploymentQuotaTx(tx, dep); err != nil {
				return err
			}
		} else {
			if err := reserveTenantResourcesTxState(tx, current.TenantID, "cloud_lease", current.ID, map[string]int64{QuotaGPUCards: current.Amount}, time.Now().UTC(), QuotaReservationReserved); err != nil {
				return err
			}
		}
		return scoped.CloudLedger().SetCloudResourceLeaseState(current.ID, cloudstore.CloudLeaseReserved, "confirmed_reserved")
	})
}
