package store

import "gorm.io/gorm"

// AgentUpgradeLatestSettled returns only the two attempts relevant to the
// batch circuit breaker, ordered by completion rather than dispatch time.
func (s *Store) AgentUpgradeLatestSettled(runID uint) ([]AgentUpgradeItem, error) {
	var items []AgentUpgradeItem
	err := s.reader().Where("run_id = ? AND started_at IS NOT NULL AND finished_at IS NOT NULL AND phase NOT IN ?", runID, []string{"queued", "draining", "transferring", "waiting_registration", "observing_recovery"}).Order("finished_at DESC, id DESC").Limit(2).Find(&items).Error
	return items, err
}

func addAgentUpgradeSettlementIndex(db *gorm.DB) error {
	if !db.Migrator().HasTable(&AgentUpgradeItem{}) || db.Migrator().HasIndex(&AgentUpgradeItem{}, "idx_agent_upgrade_settled") {
		return nil
	}
	return db.Migrator().CreateIndex(&AgentUpgradeItem{}, "idx_agent_upgrade_settled")
}
