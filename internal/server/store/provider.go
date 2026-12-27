package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/server/messages"
	cloudstore "aiseed.ai/aiseed/internal/server/store/zstack/cloud"
)

// ---- providers ----

// CreateProvider persists a provider with pre-encrypted credentials.
func (s *Store) CreateProvider(p *Provider) (*Provider, error) {
	if p.TenantID == 0 {
		if tenant, err := ensureDefaultTenant(s.db); err == nil {
			p.TenantID = tenant.ID
		} else {
			return nil, err
		}
	}
	if p.State == "" {
		p.State = "valid"
	}
	if err := s.db.Create(p).Error; err != nil {
		return nil, err
	}
	s.Bus.PublishChange("provider", uintKey(p.ID), "created")
	return p, nil
}

// GetProviderForTenant loads a provider only when it belongs to tenantID.
// Callers handling a normal tenant request must use this method instead of
// GetProvider so a known provider ID cannot enumerate another tenant.
func (s *Store) GetProviderForTenant(id, tenantID uint) (*Provider, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var p Provider
	err := s.db.Where("id = ? AND tenant_id = ?", id, tenantID).First(&p).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &p, err
}

// ListProvidersForTenant lists only provider accounts owned by tenantID.
func (s *Store) ListProvidersForTenant(tenantID uint) ([]Provider, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var ps []Provider
	err := s.db.Where("tenant_id = ?", tenantID).Order("id desc").Find(&ps).Error
	return ps, err
}

// UpdateProvider updates a provider's display name, encrypted credentials, and
// state while keeping the row identity intact.
func (s *Store) UpdateProvider(id uint, name, credsCipher, state string) (*Provider, error) {
	updates := map[string]any{
		"name":         name,
		"creds_cipher": credsCipher,
	}
	if state != "" {
		updates["state"] = state
	}
	if err := s.db.Model(&Provider{}).Where("id = ?", id).Updates(updates).Error; err != nil {
		return nil, err
	}
	return s.GetProvider(id)
}

func (s *Store) UpdateProviderForTenant(id, tenantID uint, name, credsCipher, state string) (*Provider, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	updates := map[string]any{"name": name, "creds_cipher": credsCipher}
	if state != "" {
		updates["state"] = state
	}
	result := s.db.Model(&Provider{}).Where("id = ? AND tenant_id = ?", id, tenantID).Updates(updates)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, ErrNotFound
	}
	return s.GetProviderForTenant(id, tenantID)
}

// GetProvider loads a provider by id.
func (s *Store) GetProvider(id uint) (*Provider, error) {
	var p Provider
	err := s.db.First(&p, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &p, err
}

// ListProviders returns all providers.
func (s *Store) ListProviders() ([]Provider, error) {
	var ps []Provider
	err := s.db.Order("id desc").Find(&ps).Error
	return ps, err
}

// DeleteProvider removes a provider and its instances.
func (s *Store) DeleteProvider(id uint) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("provider_id = ?", id).Delete(&ProviderInstance{}).Error; err != nil {
			return err
		}
		if err := tx.Where("provider_id = ?", id).Delete(&ProviderBootstrapToken{}).Error; err != nil {
			return err
		}
		if err := tx.Where("provider_id = ?", id).Delete(&cloudstore.CloudHost{}).Error; err != nil {
			return err
		}
		// Clusters (Kubernetes and Slurm) made from the account stay, as entries
		// made by hand.
		if err := tx.Model(&KubeCluster{}).Where("provider_id = ?", id).Updates(map[string]any{"provider_id": nil, "provider_cluster_id": ""}).Error; err != nil {
			return err
		}
		if err := tx.Model(&SlurmCluster{}).Where("provider_id = ?", id).Updates(map[string]any{"provider_id": nil, "provider_cluster_id": ""}).Error; err != nil {
			return err
		}
		return tx.Delete(&Provider{}, id).Error
	})
}

func (s *Store) DeleteProviderForTenant(id, tenantID uint) error {
	if tenantID == 0 {
		return ErrTenantContextRequired
	}
	var p Provider
	if err := s.db.Where("id = ? AND tenant_id = ?", id, tenantID).First(&p).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	return s.DeleteProvider(id)
}

// SetProviderState updates validity.
func (s *Store) SetProviderState(id uint, state string) error {
	return s.db.Model(&Provider{}).Where("id = ?", id).Update("state", state).Error
}

// ---- provider instances ----

// An HPC cluster's compute node is an instance named "<cluster id>_<node
// name>" (Alibaba Cloud E-HPC), where the node name is what the cluster's
// scheduler calls the node.

// HPCNodeName is the scheduler's name for the compute node whose instance is
// called instanceName in cluster clusterID; false when the instance is not
// named that way.
func HPCNodeName(clusterID, instanceName string) (string, bool) {
	return strings.CutPrefix(instanceName, clusterID+"_")
}

// HPCInstanceName is HPCNodeName's inverse.
func HPCInstanceName(clusterID, nodeName string) string { return clusterID + "_" + nodeName }

// UpsertProviderInstance records/updates a discovered instance.
func (s *Store) UpsertProviderInstance(pi *ProviderInstance) error {
	return upsertProviderInstance(s.db, pi)
}

func upsertProviderInstance(db *gorm.DB, pi *ProviderInstance) error {
	var existing ProviderInstance
	err := db.Where("provider_id = ? AND external_id = ?", pi.ProviderID, pi.ExternalID).First(&existing).Error
	if err == nil {
		pi.ID = existing.ID
		pi.NodeID = existing.NodeID // preserve linkage
		if pi.NodeID == 0 {
			pi.NodeID = slurmNodeOfInstance(db, pi)
		}
		return db.Model(&existing).Select(
			"name", "gpu_model", "gpu_count", "power", "price_per_hr", "region", "public_ip",
			"ssh_port", "ssh_user", "ssh_connections", "kind", "managed_cluster",
			"hpc_cluster_id", "hpc_cluster_name", "hpc_scheduler", "hpc_scheduler_version", "node_id", "updated_at",
		).Updates(pi).Error
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if pi.NodeID == 0 {
		pi.NodeID = slurmNodeOfInstance(db, pi)
	}
	return db.Create(pi).Error
}

// SyncProviderInstances makes a provider's rows match one complete vendor
// listing in a single transaction: listed instances are upserted (keeping any
// node link) and rows for instances absent from the listing are removed, so a
// released instance stops being shown. Callers pass only a listing the vendor
// returned successfully; an empty listing means every instance is gone. Nodes
// linked to removed rows are kept, see removeProviderInstances.
func (s *Store) SyncProviderInstances(providerID uint, listed []ProviderInstance) error {
	var stopped []string
	err := s.db.Transaction(func(tx *gorm.DB) error {
		// The listing is the account's as of now, recorded with it. UpdateColumn leaves updated_at, which edits own.
		if err := tx.Model(&Provider{}).Where("id = ?", providerID).UpdateColumn("synced_at", time.Now().UTC()).Error; err != nil {
			return err
		}
		keep := make([]string, 0, len(listed))
		for i := range listed {
			pi := listed[i]
			pi.ProviderID = providerID
			if err := upsertProviderInstance(tx, &pi); err != nil {
				return fmt.Errorf("persist provider instance %s: %w", pi.ExternalID, err)
			}
			keep = append(keep, pi.ExternalID)
		}
		query := tx.Where("provider_id = ?", providerID)
		if len(keep) > 0 {
			query = query.Where("external_id NOT IN ?", keep)
		}
		var gone []ProviderInstance
		if err := query.Find(&gone).Error; err != nil {
			return err
		}
		var err error
		stopped, err = removeProviderInstances(tx, gone)
		return err
	})
	if err != nil {
		return err
	}
	s.publishRecoveryStopped(stopped)
	return nil
}

// DeleteProviderInstance removes one instance row after the vendor confirmed
// its release. Removing an absent row succeeds, so a retried release does not
// fail on bookkeeping. A linked node is kept, see removeProviderInstances.
func (s *Store) DeleteProviderInstance(providerID uint, externalID string) error {
	var stopped []string
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var gone []ProviderInstance
		if err := tx.Where("provider_id = ? AND external_id = ?", providerID, externalID).Find(&gone).Error; err != nil {
			return err
		}
		var err error
		stopped, err = removeProviderInstances(tx, gone)
		return err
	})
	if err != nil {
		return err
	}
	s.publishRecoveryStopped(stopped)
	s.Bus.PublishChange("provider", uintKey(providerID), "instance_deleted")
	return nil
}

// removeProviderInstances deletes rows whose vendor instance no longer exists.
// The linked aiseed nodes stay (their deployments and history are the
// operator's to clean up), but SSH recovery for them is stopped: the row was
// the only record tying a node to its vendor instance, and the recovery loop
// reads it to learn that the machine is gone. It returns the stopped nodes'
// UUIDs so the caller can publish after commit.
func removeProviderInstances(tx *gorm.DB, gone []ProviderInstance) ([]string, error) {
	if len(gone) == 0 {
		return nil, nil
	}
	ids := make([]uint, 0, len(gone))
	nodeIDs := make([]uint, 0, len(gone))
	for _, pi := range gone {
		ids = append(ids, pi.ID)
		if pi.NodeID != 0 {
			nodeIDs = append(nodeIDs, pi.NodeID)
		}
	}
	if err := tx.Where("id IN ?", ids).Delete(&ProviderInstance{}).Error; err != nil {
		return nil, err
	}
	if len(nodeIDs) == 0 {
		return nil, nil
	}
	var nodes []Node
	if err := tx.Select("id", "uuid").Where("id IN ?", nodeIDs).Find(&nodes).Error; err != nil {
		return nil, err
	}
	if len(nodes) == 0 {
		return nil, nil
	}
	if err := tx.Model(&Node{}).Where("id IN ?", nodeIDs).Updates(map[string]any{
		"recovery_phase": RecoveryPhaseStopped, "last_recovery_error": RecoveryStoppedProviderInstanceGone,
		"last_recovery_code": messages.ErrorRecoveryProviderInstanceGone,
	}).Error; err != nil {
		return nil, err
	}
	uuids := make([]string, 0, len(nodes))
	for _, n := range nodes {
		uuids = append(uuids, n.UUID)
	}
	return uuids, nil
}

func (s *Store) publishRecoveryStopped(uuids []string) {
	for _, uuid := range uuids {
		s.publishNode(uuid, "recovery:"+RecoveryPhaseStopped)
	}
}

// ProviderInstances lists a provider's instances.
func (s *Store) ProviderInstances(providerID uint) ([]ProviderInstance, error) {
	var pis []ProviderInstance
	err := s.db.Where("provider_id = ?", providerID).Order("id asc").Find(&pis).Error
	return pis, err
}

func (s *Store) ProviderInstancesForTenant(providerID, tenantID uint) ([]ProviderInstance, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var pis []ProviderInstance
	err := s.db.Table("provider_instances").
		Joins("JOIN providers ON providers.id = provider_instances.provider_id").
		Where("provider_instances.provider_id = ? AND providers.tenant_id = ?", providerID, tenantID).
		Order("provider_instances.id asc").Find(&pis).Error
	return pis, err
}

// ProviderInstanceByExternalID is one stored instance of a provider, or nil
// when the last sync did not list it.
func (s *Store) ProviderInstanceByExternalID(providerID uint, externalID string) (*ProviderInstance, error) {
	var pi ProviderInstance
	err := s.db.Where("provider_id = ? AND external_id = ?", providerID, externalID).First(&pi).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &pi, nil
}

func (s *Store) ProviderInstanceByExternalIDForTenant(providerID, tenantID uint, externalID string) (*ProviderInstance, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var pi ProviderInstance
	err := s.db.Table("provider_instances").
		Joins("JOIN providers ON providers.id = provider_instances.provider_id").
		Where("provider_instances.provider_id = ? AND provider_instances.external_id = ? AND providers.tenant_id = ?", providerID, externalID, tenantID).
		First(&pi).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &pi, nil
}

// LinkProviderInstanceNode ties a provider instance to a aiseed node.
func (s *Store) LinkProviderInstanceNode(providerID uint, externalID string, nodeID uint) error {
	return s.db.Model(&ProviderInstance{}).
		Where("provider_id = ? AND external_id = ?", providerID, externalID).
		Update("node_id", nodeID).Error
}

// CreateProviderBootstrapToken is deprecated. It is retained for old database
// tooling and must not be used for new agent installation flows.
func (s *Store) CreateProviderBootstrapToken(providerID uint, externalID, token string, ttl time.Duration) (*ProviderBootstrapToken, error) {
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	tok := &ProviderBootstrapToken{
		TokenHash:  HashToken(token),
		ProviderID: providerID,
		ExternalID: externalID,
		ExpiresAt:  time.Now().UTC().Add(ttl),
	}
	if err := s.db.Create(tok).Error; err != nil {
		return nil, err
	}
	return tok, nil
}

// SetProviderBootstrapTokenNode is deprecated legacy bookkeeping.
func (s *Store) SetProviderBootstrapTokenNode(tokenID, nodeID uint) error {
	return s.db.Model(&ProviderBootstrapToken{}).Where("id = ?", tokenID).Update("node_id", nodeID).Error
}

// ---- settings ----

// GetSetting returns a setting's JSON value ("" if absent).
func (s *Store) GetSetting(key SettingKey) string {
	value, _ := s.LookupSetting(key)
	return value
}

// LookupSetting distinguishes an absent setting from a storage failure. Network
// policy readers must not interpret a failed lookup as permission to go direct.
func (s *Store) LookupSetting(key SettingKey) (string, error) {
	var st Setting
	err := s.db.First(&st, "key = ?", string(key)).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return st.Value, nil
}

// SetSetting upserts a setting.
func (s *Store) SetSetting(key SettingKey, value string) error {
	st := Setting{Key: string(key), Value: value, UpdatedAt: time.Now().UTC()}
	err := s.db.Save(&st).Error
	if err == nil {
		s.Bus.PublishChange("setting", string(key), "updated")
	}
	return err
}

// SetBusinessSetting applies an authenticated settings change under the local
// member write admission, so a closed or ineligible member refuses it before
// anything commits. Startup defaults and internal writers keep SetSetting.
// The bus hint after the commit is process-local and never changes the
// committed result.
func (s *Store) SetBusinessSetting(ctx context.Context, key SettingKey, value string) error {
	if key == "" {
		return errors.New("setting key is required")
	}
	if IsInternalSchedulingSetting(key) {
		return ErrInternalSchedulingSetting
	}
	started := time.Now().UTC()
	err := s.withBusinessWriteTx(ctx, func(tx *gorm.DB) error {
		st := Setting{Key: string(key), Value: value, UpdatedAt: time.Now().UTC()}
		return tx.Save(&st).Error
	})
	s.logSettingWriteDiagnostic(ctx, "transaction_returned", started, err)
	if err != nil || s.Bus == nil {
		return err
	}
	started = time.Now().UTC()
	s.Bus.PublishChange("setting", string(key), "updated")
	s.logSettingWriteDiagnostic(ctx, "post_commit_notify_call_returned", started, nil)
	return nil
}

// DeleteSetting removes a setting. Deleting an absent key succeeds, so callers
// can clear a value without first checking whether it was ever set.
func (s *Store) DeleteSetting(key SettingKey) error {
	if err := s.db.Where("key = ?", string(key)).Delete(&Setting{}).Error; err != nil {
		return err
	}
	s.Bus.PublishChange("setting", string(key), "deleted")
	return nil
}

// AllSettings returns public configuration as a map. Controller fencing facts
// share the table but are not JSON documents and are never listed.
func (s *Store) AllSettings() (map[string]string, error) {
	var all []Setting
	if err := s.db.Where("key NOT IN ?", []string{schedulingGenerationSetting, schedulingOwnerSetting, schedulingConfirmationSetting}).Find(&all).Error; err != nil {
		return nil, err
	}
	m := make(map[string]string, len(all))
	for _, st := range all {
		m[st.Key] = st.Value
	}
	return m, nil
}

// NodeProvider is where a node rented through a cloud account runs: the
// provider kind and the region the provider reported for the instance.
type NodeProvider struct {
	Kind   string
	Region string
}

// NodeProviders says, for each of nodeIDs that was rented through a provider
// account, where it runs. Nodes added by hand are absent.
func (s *Store) NodeProviders(nodeIDs []uint) (map[uint]NodeProvider, error) {
	out := map[uint]NodeProvider{}
	if len(nodeIDs) == 0 {
		return out, nil
	}
	var rows []struct {
		NodeID uint
		Kind   string
		Region string
	}
	err := s.reader().Table("provider_instances").
		Select("provider_instances.node_id AS node_id, providers.kind AS kind, provider_instances.region AS region").
		Joins("JOIN providers ON providers.id = provider_instances.provider_id").
		Where("provider_instances.node_id IN ?", nodeIDs).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.NodeID] = NodeProvider{Kind: strings.TrimSpace(row.Kind), Region: strings.TrimSpace(row.Region)}
	}
	return out, nil
}

// accountInstances keeps the instances that are an account's own. A managed
// Kubernetes cluster's node, and a compute node of an HPC cluster (E-HPC),
// are listed by the vendor among the account's instances, but they are the
// cluster's: they join through the cluster (its DaemonSet, its Slurm entry),
// and their lifecycle is the node pool's or the queue's, so the user does not
// count or manage them as instances. This is the one place that rule is
// written.
func accountInstances(db *gorm.DB) *gorm.DB {
	return db.Where("(managed_cluster = '' OR managed_cluster IS NULL) AND (hpc_cluster_id = '' OR hpc_cluster_id IS NULL)")
}

// AccountInstances are an account's own instances, in id order: what its
// instance list shows and its instance count counts.
func (s *Store) AccountInstances(providerID uint) ([]ProviderInstance, error) {
	var pis []ProviderInstance
	err := accountInstances(s.reader().Where("provider_id = ?", providerID)).Order("id asc").Find(&pis).Error
	return pis, err
}

func (s *Store) AccountInstancesForTenant(providerID, tenantID uint) ([]ProviderInstance, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var pis []ProviderInstance
	query := accountInstances(s.reader().Table("provider_instances").
		Joins("JOIN providers ON providers.id = provider_instances.provider_id").
		Where("provider_instances.provider_id = ? AND providers.tenant_id = ?", providerID, tenantID))
	err := query.Order("provider_instances.id asc").Find(&pis).Error
	return pis, err
}

// AccountInstanceCounts counts every account's own instances in one grouped
// query, keyed by provider id; an account without any is absent.
func (s *Store) AccountInstanceCounts() (map[uint]int, error) {
	var rows []struct {
		ProviderID uint
		Instances  int
	}
	err := accountInstances(s.reader().Model(&ProviderInstance{})).
		Select("provider_id, COUNT(*) AS instances").Group("provider_id").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make(map[uint]int, len(rows))
	for _, r := range rows {
		out[r.ProviderID] = r.Instances
	}
	return out, nil
}

func (s *Store) AccountInstanceCountsForTenant(tenantID uint) (map[uint]int, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var rows []struct {
		ProviderID uint
		Instances  int
	}
	err := accountInstances(s.reader().Model(&ProviderInstance{}).
		Joins("JOIN providers ON providers.id = provider_instances.provider_id").
		Where("providers.tenant_id = ?", tenantID)).
		Select("provider_instances.provider_id AS provider_id, COUNT(*) AS instances").
		Group("provider_instances.provider_id").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make(map[uint]int, len(rows))
	for _, row := range rows {
		out[row.ProviderID] = row.Instances
	}
	return out, nil
}
