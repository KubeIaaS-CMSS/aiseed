package dto

import "time"

// NodeEnrollmentStatus is the shared node enrollment token without the
// secret: the prefix lets an operator recognize the token on a host.
type NodeEnrollmentStatus struct {
	Enabled     bool       `json:"enabled"`
	TokenPrefix string     `json:"token_prefix,omitempty"`
	CreatedAt   *time.Time `json:"created_at,omitempty"`
}

// NodeEnrollmentToken adds the one-time token and a command every node can
// run, both shown only when the token is created or rotated.
type NodeEnrollmentToken struct {
	Enabled        bool       `json:"enabled"`
	TokenPrefix    string     `json:"token_prefix,omitempty"`
	CreatedAt      *time.Time `json:"created_at,omitempty"`
	Token          string     `json:"token"`
	InstallCommand string     `json:"install_command"`
}

// NodeEnrollRequest is what an agent sends to trade the shared enrollment
// token for its own node token. NodeUUID is generated and kept in the agent's
// state directory, so a reinstall returns the same node.
type NodeEnrollRequest struct {
	Token     string `json:"token"`
	NodeUUID  string `json:"node_uuid"`
	Name      string `json:"name"`
	ServerURL string `json:"server_url"`
}

// NodeEnrollResponse is the identity the agent now uses.
type NodeEnrollResponse struct {
	NodeUUID  string `json:"node_uuid"`
	NodeToken string `json:"node_token"`
}
