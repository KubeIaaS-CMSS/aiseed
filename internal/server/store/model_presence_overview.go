package store

// ModelIDs reads only registration identities for fleet presence statistics.
func (s *Store) ModelIDs() ([]uint, error) {
	var ids []uint
	err := s.reader().Model(&Model{}).Pluck("id", &ids).Error
	return ids, err
}
