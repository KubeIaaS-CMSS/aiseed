package store

import (
	"errors"

	"gorm.io/gorm"
)

var (
	// ErrTakeoverSelf refuses moving a served name onto the deployment that
	// already holds it: the move is defined between two different
	// deployments.
	ErrTakeoverSelf = errors.New("a deployment cannot take over its own served name")
	// ErrTakeoverNoName refuses a takeover whose source has no served name to
	// give: there is nothing to move.
	ErrTakeoverNoName = errors.New("the source deployment has no served name")
)

// TransferServedName moves the served name and the deployment-scoped key
// grants from one deployment to another in one transaction (ADR 0094): the
// source gives its name up and keeps running, reachable from the console
// only, while the target answers under the name from the next route-table
// rebuild. A key scoped to the source allows the target instead — the grant
// moves, it is not copied, so a key scoped to both keeps a single row, on
// the target.
//
// The name is the only serving identity that moves: instances keep the
// engine names they were launched with and the gateway rewrites the public
// name per instance, so no replica restarts. Whether the target is ready to
// serve is the caller's advisory check; what this transaction guarantees is
// that the name and the grants move together or not at all.
//
// Returns the moved name and the prefixes of the keys whose cached scope
// must be forgotten.
func (s *Store) TransferServedName(fromID, toID uint) (string, []string, error) {
	if fromID == toID {
		return "", nil, ErrTakeoverSelf
	}
	var name string
	var prefixes []string
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var from, to Deployment
		if err := tx.Select("ID", "Name", "ServedName", "State").First(&from, fromID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if err := tx.Select("ID", "State").First(&to, toID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		// A deleting deployment's name is already treated as released, and
		// its row is on the way out; neither side of the move can be it.
		if from.State == DeployDeleting || to.State == DeployDeleting {
			return ErrStateChanged
		}
		if from.ServedName == "" {
			return ErrTakeoverNoName
		}
		name = from.ServedName
		if err := tx.Model(&APIKey{}).
			Joins("JOIN api_key_deployments g ON g.api_key_id = api_keys.id").
			Where("g.deployment_id = ?", fromID).
			Pluck("api_keys.prefix", &prefixes).Error; err != nil {
			return err
		}
		// A key scoped to both deployments would get a duplicate primary key
		// from the move; its source row goes, the target row it already has
		// is the grant.
		if err := tx.Where("deployment_id = ? AND api_key_id IN (?)",
			fromID, tx.Model(&APIKeyDeployment{}).Select("api_key_id").Where("deployment_id = ?", toID)).
			Delete(&APIKeyDeployment{}).Error; err != nil {
			return err
		}
		if err := tx.Model(&APIKeyDeployment{}).Where("deployment_id = ?", fromID).
			Update("deployment_id", toID).Error; err != nil {
			return err
		}
		if err := tx.Model(&Deployment{}).Where("id = ?", fromID).Update("served_name", "").Error; err != nil {
			return err
		}
		return tx.Model(&Deployment{}).Where("id = ?", toID).Update("served_name", name).Error
	})
	// Forget the cached scopes even when the write failed: re-reading them is
	// always safe, trusting a possibly moved one is not.
	for _, prefix := range prefixes {
		s.apiKeys.forget(prefix)
	}
	if err == nil {
		for _, prefix := range prefixes {
			s.Bus.PublishChange("apikey", prefix, "updated")
		}
		s.Bus.PublishChange("deployment", uintKey(fromID), "takeover")
		s.Bus.PublishChange("deployment", uintKey(toID), "takeover")
	}
	return name, prefixes, err
}
