package api

import (
	"context"

	"aiseed.ai/aiseed/internal/server/aihelper"
)

// AIService is the AI helper as the API sees it (implemented by the app).
type AIService interface {
	AvailableForTenant(uint) bool
	Ask(ctx context.Context, req aihelper.AskRequest) (aihelper.Result, error)
	AskStream(ctx context.Context, req aihelper.AskRequest) (<-chan aihelper.Event, error)
	InstanceFindings(tenantID uint, instanceUUID string) ([]aihelper.Finding, error)
	ModelFit(tenantID, modelID uint) (aihelper.Fit, error)
	// ToolEnv is what the assistant's tools read for a caller other than an
	// ask - the MCP endpoint - reading the platform API through api.
	ToolEnv(api aihelper.APIReader) aihelper.ToolEnv
}
