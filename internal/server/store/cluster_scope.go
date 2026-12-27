package store

func (s *Store) KubeClustersForTenant(tenantID uint) ([]KubeCluster, error) {
	ids, err := s.resourceIDsForTenantAction(tenantID, ResourceTypeKubeCluster, GrantActionRead)
	if err != nil {
		return nil, err
	}
	var rows []KubeCluster
	err = s.reader().Where("id IN ?", ids).Order("id").Find(&rows).Error
	return rows, err
}

func (s *Store) KubeClusterByUUIDForTenant(uuid string, tenantID uint) (*KubeCluster, error) {
	return s.KubeClusterByUUIDForTenantAction(uuid, tenantID, GrantActionRead)
}

func (s *Store) KubeClusterByUUIDForTenantAction(uuid string, tenantID uint, action string) (*KubeCluster, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	row, err := s.KubeClusterByUUID(uuid)
	if err != nil {
		return nil, err
	}
	ids, err := s.resourceIDsForTenantAction(tenantID, ResourceTypeKubeCluster, action, row.ID)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, ErrNotFound
	}
	return row, nil
}

func (s *Store) SlurmClustersForTenant(tenantID uint) ([]SlurmCluster, error) {
	ids, err := s.resourceIDsForTenantAction(tenantID, ResourceTypeSlurmCluster, GrantActionRead)
	if err != nil {
		return nil, err
	}
	var rows []SlurmCluster
	err = s.reader().Where("id IN ?", ids).Order("id").Find(&rows).Error
	return rows, err
}

func (s *Store) SlurmClusterByUUIDForTenant(uuid string, tenantID uint) (*SlurmCluster, error) {
	return s.SlurmClusterByUUIDForTenantAction(uuid, tenantID, GrantActionRead)
}

func (s *Store) SlurmClusterByUUIDForTenantAction(uuid string, tenantID uint, action string) (*SlurmCluster, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	row, err := s.SlurmClusterByUUID(uuid)
	if err != nil {
		return nil, err
	}
	ids, err := s.resourceIDsForTenantAction(tenantID, ResourceTypeSlurmCluster, action, row.ID)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, ErrNotFound
	}
	return row, nil
}
