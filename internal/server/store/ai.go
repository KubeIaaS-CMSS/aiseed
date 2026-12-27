package store

import (
	"errors"
	"strings"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/server/auth"
)

const encryptedAIKeyPrefix = "enc:v1:"

const (
	AIConfigSourceExternal         = "external"
	AIConfigSourceInferenceService = "inference_service"
)

// ErrAIDefaultRequired answers a patch that would clear the mark on the only
// service the assistant uses. The platform is fully usable without AI, so a
// service may be deleted - but while any service is stored, exactly one of them
// is the one the assistant sends to, and clearing that mark would leave the
// console showing services the assistant no longer uses with nothing saying
// which one it does.
var ErrAIDefaultRequired = errors.New("the only default AI service cannot stop being the default")

// EncryptAIKey seals a secret of an AI service for storage: its API key, and
// the custom proxy URL, which carries the proxy's login.
func EncryptAIKey(box *auth.Secretbox, key string) (string, error) {
	if key == "" {
		return "", nil
	}
	if box == nil {
		return "", errors.New("AI key encryption is not configured")
	}
	encoded, err := box.Encrypt([]byte(key))
	if err != nil {
		return "", err
	}
	return encryptedAIKeyPrefix + encoded, nil
}

func DecryptAIKey(box *auth.Secretbox, value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if !strings.HasPrefix(value, encryptedAIKeyPrefix) {
		// Early releases stored the key in plaintext. Keep compatibility for
		// old rows; new writes are always encrypted by the API before
		// persistence.
		return value, nil
	}
	if box == nil {
		return "", errors.New("AI key decryption is not configured")
	}
	plain, err := box.Decrypt(strings.TrimPrefix(value, encryptedAIKeyPrefix))
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// CreateAIConfig stores an LLM endpoint config. If it's the first or marked
// default, it becomes the default (unsetting others).
func (s *Store) CreateAIConfig(c *AIConfig) (*AIConfig, error) {
	if c == nil {
		return nil, ErrNotFound
	}
	// Legacy single-tenant writers explicitly create in the installation's
	// default tenant. Unassigned rows are never shared by read-time fallback.
	if c.TenantID == 0 {
		tenant, err := ensureDefaultTenant(s.db)
		if err != nil {
			return nil, err
		}
		c.TenantID = tenant.ID
	}
	return s.createAIConfig(c, c.TenantID)
}

// CreateAIConfigForTenant stores an integration owned by tenantID.
func (s *Store) CreateAIConfigForTenant(tenantID uint, c *AIConfig) (*AIConfig, error) {
	if c == nil || tenantID == 0 {
		return nil, ErrNotFound
	}
	c.TenantID = tenantID
	return s.createAIConfig(c, tenantID)
}

func (s *Store) createAIConfig(c *AIConfig, tenantID uint) (*AIConfig, error) {
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var count int64
		query := tx.Model(&AIConfig{}).Where("tenant_id = ?", tenantID)
		if err := query.Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			c.IsDefault = true
		}
		if c.IsDefault {
			query = tx.Model(&AIConfig{}).Where("tenant_id = ? AND is_default = ?", tenantID, true)
			if err := query.Update("is_default", false).Error; err != nil {
				return err
			}
		}
		return tx.Create(c).Error
	})
	if err != nil {
		return nil, err
	}
	s.Bus.PublishChange("ai", uintKey(c.ID), "created")
	return c, nil
}

// ListAIConfigs returns all AI configs, newest first. The order is part of the
// contract: the console lists what this returns, and the default that takes over
// when one is removed is the newest remaining service, so the promoted row is
// the one the operator sees on top.
func (s *Store) ListAIConfigs() ([]AIConfig, error) {
	var cs []AIConfig
	err := s.db.Order("id desc").Find(&cs).Error
	return cs, err
}

func (s *Store) ListAIConfigsForTenant(tenantID uint) ([]AIConfig, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var cs []AIConfig
	err := s.db.Where("tenant_id = ?", tenantID).Order("id desc").Find(&cs).Error
	return cs, err
}

// ListAIDeploymentSources returns deployment rows for the AI assistant picker.
// The API layer applies the inference contract and lifecycle rules; keeping
// the broad deployment read here avoids adding another direct ListDeployments
// caller to the API package.
func (s *Store) ListAIDeploymentSources() ([]Deployment, error) {
	var deployments []Deployment
	err := s.db.Order("id desc").Find(&deployments).Error
	return deployments, err
}

func (s *Store) ListAIDeploymentSourcesForTenant(tenantID uint) ([]Deployment, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var deployments []Deployment
	err := s.db.Where("tenant_id = ?", tenantID).Order("id desc").Find(&deployments).Error
	return deployments, err
}

// DefaultAIConfig returns the default AI config, or ErrNotFound if none.
//
// There is no fallback to an arbitrary row: one is the default or the assistant
// has nothing to send to. A fallback that picks a row the console does not mark
// is how an operator ends up with every question, and every seed of platform
// context, going to a provider they thought they had replaced - the row it used
// to pick was the OLDEST (id ascending) while the console lists the NEWEST
// first, so the two disagreed about which service was in use. The invariant -
// exactly one default while at least one service is stored - is kept by create,
// update and delete, by the ai_config_single_default migration that repairs a
// database written by an older build, and by that migration's partial unique
// index.
func (s *Store) DefaultAIConfig() (*AIConfig, error) {
	var c AIConfig
	err := s.db.Where("is_default = ?", true).First(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *Store) DefaultAIConfigForTenant(tenantID uint) (*AIConfig, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var c AIConfig
	err := s.db.Where("tenant_id = ? AND is_default = ?", tenantID, true).First(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// AIConfigByID reads one config, or ErrNotFound.
func (s *Store) AIConfigByID(id uint) (*AIConfig, error) {
	var c AIConfig
	if id == 0 {
		return nil, ErrNotFound
	}
	if err := s.db.First(&c, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &c, nil
}

func (s *Store) AIConfigByIDForTenant(id, tenantID uint) (*AIConfig, error) {
	var c AIConfig
	if id == 0 || tenantID == 0 {
		return nil, ErrNotFound
	}
	if err := s.db.Where("id = ? AND tenant_id = ?", id, tenantID).First(&c).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &c, nil
}

// AIConfigPatch is a partial change to an AI config: a nil field keeps the
// stored value. APIKey is the ciphertext to store, not a plaintext key.
type AIConfigPatch struct {
	Name         *string
	Preset       *string
	Source       *string
	DeploymentID **uint
	BaseURL      *string
	APIKey       *string
	Model        *string
	IsDefault    *bool
	// ProxyMode and ProxyURL change together: the caller clears the URL when
	// the mode leaves custom. ProxyURL is the ciphertext to store.
	ProxyMode  *string
	ProxyURL   *string
	ImageInput *bool
}

// UpdateAIConfig applies a patch and answers the row as stored. Marking one
// config the default clears the mark on the others in the same transaction, so
// at most one is ever marked; clearing the mark on the one default is refused
// with ErrAIDefaultRequired rather than leaving every stored service unused,
// because a second default is the only way to move the assistant elsewhere and
// removing a service is the way to stop using the assistant.
func (s *Store) UpdateAIConfig(id uint, patch AIConfigPatch) (*AIConfig, error) {
	return s.updateAIConfig(id, 0, patch)
}

func (s *Store) UpdateAIConfigForTenant(id, tenantID uint, patch AIConfigPatch) (*AIConfig, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	return s.updateAIConfig(id, tenantID, patch)
}

func (s *Store) updateAIConfig(id, tenantID uint, patch AIConfigPatch) (*AIConfig, error) {
	var out AIConfig
	if id == 0 {
		return nil, ErrNotFound
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		query := tx
		if tenantID != 0 {
			query = query.Where("tenant_id = ?", tenantID)
		}
		if err := query.First(&out, id).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		} else if err != nil {
			return err
		}

		if patch.IsDefault != nil && !*patch.IsDefault && out.IsDefault {
			return ErrAIDefaultRequired
		}
		updates := map[string]any{}
		if patch.Name != nil {
			updates["name"] = *patch.Name
		}
		if patch.Preset != nil {
			updates["preset"] = *patch.Preset
		}
		if patch.Source != nil {
			updates["source"] = *patch.Source
		}
		if patch.DeploymentID != nil {
			if *patch.DeploymentID == nil {
				updates["deployment_id"] = nil
			} else {
				updates["deployment_id"] = **patch.DeploymentID
			}
		}
		if patch.BaseURL != nil {
			updates["base_url"] = *patch.BaseURL
		}
		if patch.APIKey != nil {
			updates["api_key"] = *patch.APIKey
		}
		if patch.Model != nil {
			updates["model"] = *patch.Model
		}
		if patch.ProxyMode != nil {
			updates["proxy_mode"] = *patch.ProxyMode
		}
		if patch.ProxyURL != nil {
			updates["proxy_url"] = *patch.ProxyURL
		}
		if patch.ImageInput != nil {
			updates["image_input"] = *patch.ImageInput
		}
		if patch.IsDefault != nil {
			if *patch.IsDefault {
				q := tx.Model(&AIConfig{}).Where("tenant_id = ? AND is_default = ? AND id <> ?", out.TenantID, true, id)
				if err := q.Update("is_default", false).Error; err != nil {
					return err
				}
			}
			updates["is_default"] = *patch.IsDefault
		}
		if len(updates) > 0 {
			q := tx.Model(&AIConfig{}).Where("id = ? AND tenant_id = ?", id, out.TenantID)
			if err := q.Updates(updates).Error; err != nil {
				return err
			}
		}
		return tx.First(&out, id).Error
	})
	if err != nil {
		return nil, err
	}
	s.Bus.PublishChange("ai", uintKey(id), "updated")
	return &out, nil
}

// DeleteAIConfig removes a config and answers the id that took over as the
// default, 0 when none did. A missing id is ErrNotFound: answering success for
// a row that was never there hides a stale console from the operator.
//
// Removing the default hands the mark to the newest remaining service in the
// same transaction, so the assistant is never left pointing at nothing while
// services are stored; that is the row the console lists first, and the id comes
// back so the console can say which service the assistant moved to instead of
// letting the privacy notice change host unannounced.
func (s *Store) DeleteAIConfig(id uint) (uint, error) {
	return s.deleteAIConfig(id, 0)
}

func (s *Store) DeleteAIConfigForTenant(id, tenantID uint) (uint, error) {
	if tenantID == 0 {
		return 0, ErrTenantContextRequired
	}
	return s.deleteAIConfig(id, tenantID)
}

func (s *Store) deleteAIConfig(id, tenantID uint) (uint, error) {
	var promoted uint
	if id == 0 {
		return 0, ErrNotFound
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var row AIConfig
		query := tx
		if tenantID != 0 {
			query = query.Where("tenant_id = ?", tenantID)
		}
		if err := query.First(&row, id).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		deleteQuery := tx.Where("id = ? AND tenant_id = ?", id, row.TenantID)
		deleted := deleteQuery.Delete(&AIConfig{})
		if deleted.Error != nil {
			return deleted.Error
		}
		if deleted.RowsAffected == 0 {
			return ErrNotFound
		}
		if !row.IsDefault {
			return nil
		}
		var survivor AIConfig
		survivorQuery := tx.Where("tenant_id = ?", row.TenantID).Order("id desc")
		err := survivorQuery.First(&survivor).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// The last service is gone: nothing is configured, which is a
			// state the product supports.
			return nil
		}
		if err != nil {
			return err
		}
		if err := tx.Model(&AIConfig{}).Where("id = ?", survivor.ID).Update("is_default", true).Error; err != nil {
			return err
		}
		promoted = survivor.ID
		return nil
	})
	if err != nil {
		return 0, err
	}
	s.Bus.PublishChange("ai", uintKey(id), "deleted")
	if promoted != 0 {
		s.Bus.PublishChange("ai", uintKey(promoted), "updated")
	}
	return promoted, nil
}

// HasAIConfig reports whether any LLM endpoint is configured.
func (s *Store) HasAIConfig() bool {
	var count int64
	s.db.Model(&AIConfig{}).Count(&count)
	return count > 0
}
