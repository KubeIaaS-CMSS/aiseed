package store

// InferenceSelectionSnapshot exposes only the immutable catalog selection
// needed to resolve declared inference routes.
func (d *Deployment) InferenceSelectionSnapshot() string {
	if d == nil {
		return ""
	}
	return d.CatalogSelectionSnapshot
}
