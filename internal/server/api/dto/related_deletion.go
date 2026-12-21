package dto

// RelatedDeletionPreview describes exactly which deployment records may be
// explicitly selected; eligibility is evaluated again in the delete transaction.
type RelatedDeletionPreview struct {
	RelatedDeployments   []RelatedDeploymentDeletion `json:"related_deployments"`
	EligibleIDs          []uint                      `json:"eligible_ids"`
	Limit                int                         `json:"limit"`
	CanDelete            bool                        `json:"can_delete"`
	CanDeleteWithRelated bool                        `json:"can_delete_with_related"`
}
type RelatedDeploymentDeletion struct {
	ID            uint   `json:"id"`
	Name          string `json:"name"`
	CanDelete     bool   `json:"can_delete"`
	InstanceCount int64  `json:"instance_count"`
	State         string `json:"state"`
	ReasonCode    string `json:"reason_code,omitempty"`
}
