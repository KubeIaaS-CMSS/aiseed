package store

// DeploymentsServingName are the deployments of a served name that a batch may
// be sent to, newest first: the active ones and the stopped ones, which serve
// again once started. A deployment being deleted is neither.
func (s *Store) DeploymentsServingName(name string) ([]Deployment, error) {
	var deployments []Deployment
	err := s.reader().Where("served_name = ? AND desired_state IN ?", name, []DeploymentState{DeployActive, DeployStopped}).Order("id desc").Find(&deployments).Error
	return deployments, err
}

// DeploymentsServingNameForTenant is the tenant-scoped form used by the
// Batch model validator. Stopped deployments remain candidates because a
// batch may wait for an operator to start them.
func (s *Store) DeploymentsServingNameForTenant(name string, tenantID uint) ([]Deployment, error) {
	var deployments []Deployment
	err := s.reader().Where("served_name = ? AND desired_state IN ? AND tenant_id = ?", name, []DeploymentState{DeployActive, DeployStopped}, tenantID).Order("id desc").Find(&deployments).Error
	return deployments, err
}
