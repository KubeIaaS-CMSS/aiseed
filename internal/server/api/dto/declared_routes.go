package dto

import "aiseed.ai/aiseed/internal/server/inferenceapi"

// DeclaredRoute exposes one callable interface and its server-generated example.
type DeclaredRoute struct {
	Name     string                `json:"name"`
	Path     string                `json:"path"`
	Upstream string                `json:"upstream,omitempty"`
	Methods  []string              `json:"methods"`
	Example  *inferenceapi.Example `json:"example,omitempty"`
}
