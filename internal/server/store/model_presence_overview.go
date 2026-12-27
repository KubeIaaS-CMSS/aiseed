package store

// ModelIDs reads only registration identities for fleet presence statistics.
func (s *Store) ModelIDs() ([]uint, error) {
	var ids []uint
	err := s.reader().Model(&Model{}).Pluck("id", &ids).Error
	return ids, err
}

// ModelIDsForTenant returns only model registrations owned by tenantID.  The
// dashboard uses this narrow identity read before loading presence facts so a
// tenant's derived counts cannot include another tenant's models.
func (s *Store) ModelIDsForTenant(tenantID uint) ([]uint, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	var ids []uint
	err := s.reader().Model(&Model{}).Where("tenant_id = ?", tenantID).Pluck("id", &ids).Error
	return ids, err
}
