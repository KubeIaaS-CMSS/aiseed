package store

// SetDeploymentCatalogSelection replaces the catalog selection snapshot of
// the deployment id with to, only while it is still from and the
// deployment is not being deleted: a snapshot an edit or another refresh
// rewrote meanwhile, or a deployment whose deletion began after the caller
// read it, is not written (ErrStateChanged; reading it again tells which).
// The snapshot is the only column it writes; ErrNotFound when the deployment
// is gone.
func (s *Store) SetDeploymentCatalogSelection(id uint, from, to string) error {
	result := s.db.Model(&Deployment{}).Where("id = ? AND template_snapshot = ? AND desired_state <> ?", id, from, DeployDeleting).Update("template_snapshot", to)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		if _, err := s.GetDeployment(id); err != nil {
			return err
		}
		return ErrStateChanged
	}
	s.Bus.PublishChange("deployment", uintKey(id), "catalog_selection")
	return nil
}
