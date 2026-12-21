package api

import (
	"context"
	"encoding/json"
	"fmt"

	"aiseed.ai/aiseed/internal/proto"
)

// Metadata parsing is an optional extension of register_path. Keeping path validation
// and metadata in one agent call avoids a second NFS traversal during preview.
func callNodeParseModelMetadata(ctx context.Context, call func(context.Context, string, string, any) (json.RawMessage, error), nodeUUID, path string, storageID uint) (registerPathResponse, error) {
	raw, err := call(ctx, nodeUUID, proto.RPCRegisterPath, map[string]any{"path": path, "inspect_metadata": true, "inspect_directory": true, "storage_id": storageID})
	if err != nil {
		return registerPathResponse{}, err
	}
	var out registerPathResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("decode model metadata: %w", err)
	}
	if out.Path == "" {
		out.Path = path
	}
	return out, nil
}
