package store

import (
	"errors"
	"gorm.io/gorm"
)

// InferenceOperations is the model's opaque operation declaration.
func (m *Model) InferenceOperations() string {
	if m == nil {
		return ""
	}
	return m.Operations
}

// InferenceModelID is the model configured by this deployment.
func (d *Deployment) InferenceModelID() uint {
	if d == nil {
		return 0
	}
	return d.ModelID
}

// ModelOperations reads only the current editable declaration, by primary key.
// Interpretation belongs to inferenceapi; the store keeps the JSON opaque.
func (s *Store) ModelOperations(id uint) (string, error) {
	if s == nil || id == 0 {
		return "", ErrNotFound
	}
	var row struct{ Operations string }
	err := s.reader().Model(&Model{}).Select("operations").Where("id = ?", id).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", ErrNotFound
	}
	return row.Operations, err
}
