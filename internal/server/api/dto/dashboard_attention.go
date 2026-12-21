package dto

// DashboardAttention is a server-selected list of current fleet concerns.
// Href is empty for zero counts and unavailable sources; clients never
// derive eligibility from the number or from another inventory response.
type DashboardAttention struct {
	Total        int                       `json:"total"`
	ActiveGroups int                       `json:"active_groups"`
	Groups       []DashboardAttentionGroup `json:"groups"`
}
type DashboardAttentionGroup struct {
	Key   string `json:"key"`
	Count *int   `json:"count"`
	Href  string `json:"href"`
}
type DashboardModels struct {
	Total     int `json:"total"`
	Ready     int `json:"ready"`
	Preparing int `json:"preparing"`
	Failed    int `json:"failed"`
}
type DashboardStorage struct {
	SharedCount int                   `json:"shared_count"`
	Rows        []DashboardStorageRow `json:"rows"`
}
type DashboardStorageRow struct {
	ID        uint   `json:"id"`
	Name      string `json:"name"`
	Total     *int64 `json:"total"`
	Available *int64 `json:"available"`
	Problems  int    `json:"problems"`
}
