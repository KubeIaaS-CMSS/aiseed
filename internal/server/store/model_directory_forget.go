package store

import (
	"errors"

	"gorm.io/gorm"
)

// ForgetInspectedModelFile removes a registration while retaining its files.
// Inspection performs I/O, so both the row identity and every possible reader
// are checked again in the transaction that removes it.
func (s *Store) ForgetInspectedModelFile(expected ModelFile) error {
	err := s.db.Transaction(func(tx *gorm.DB) error {
		current, err := inspectedModelFile(tx, expected)
		if err != nil {
			return err
		}
		if err := releaseModelFileQuotaTx(tx, current); err != nil {
			return err
		}
		return tx.Delete(current).Error
	})
	if err == nil {
		s.publishModelFile(expected.ID, "deleted")
	}
	return err
}

// CheckInspectedModelFile revalidates identity and readers after inspection
// I/O, before physical removal. The caller holds the launch reservations
// through both this check and the final registration transaction.
func (s *Store) CheckInspectedModelFile(expected ModelFile) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		_, err := inspectedModelFile(tx, expected)
		return err
	})
}

func inspectedModelFile(tx *gorm.DB, expected ModelFile) (*ModelFile, error) {
	var current ModelFile
	if err := tx.First(&current, expected.ID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrStateChanged
		}
		return nil, err
	}
	if current.ModelID != expected.ModelID || current.StorageID != expected.StorageID || current.NodeID != expected.NodeID || current.Path != expected.Path || current.Acquisition != expected.Acquisition || current.State != expected.State {
		return nil, ErrStateChanged
	}
	rows := []ModelFile{current}
	if current.NodeID == 0 {
		if err := tx.Where("model_id = ? AND storage_id = ?", current.ModelID, current.StorageID).Find(&rows).Error; err != nil {
			return nil, err
		}
	}
	if err := referencedBy(tx, rows); err != nil {
		return nil, err
	}
	return &current, nil
}
