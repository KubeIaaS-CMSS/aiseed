package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"aiseed.ai/aiseed/internal/server/planning"
	"aiseed.ai/aiseed/internal/server/store"
)

// retryModelCache asks the controller to restart a failed cache copy
// (controller.RetryCacheCopy); the controller owns cache intents.
func (a *apiHandlers) retryModelCache(w http.ResponseWriter, r *http.Request) {
	var request struct {
		StorageID uint `json:"storage_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.StorageID == 0 {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "storage_id is required", map[string]any{"field": "storage_id", "detail": "storage_id is required"})
		return
	}
	modelID := parseUint(chi.URLParam(r, "id"))
	if _, err := a.modelForRequest(r.Context(), modelID); err != nil {
		writeStoreErr(w, err)
		return
	}
	node, err := a.nodeForRequest(r, chi.URLParam(r, "uuid"), store.GrantActionUse)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if _, err := a.storageForRequest(r, request.StorageID); err != nil {
		writeStoreErr(w, err)
		return
	}
	ref := store.FileRef{ModelID: modelID, NodeID: node.ID, StorageID: request.StorageID}
	if _, err := a.modelFileAtForRequest(r.Context(), ref); err != nil {
		writeStoreErr(w, err)
		return
	}
	if a.d.Preparation == nil {
		writeProductError(w, http.StatusConflict, ErrorModelCacheRetryBlocked, "cache copy retry is not available", nil)
		return
	}
	var blocked *planning.CacheRetryBlocked
	switch err := a.d.Preparation.RetryCacheCopy(r.Context(), requestTenantID(r.Context()), ref); {
	case err == nil:
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "pending"})
	case errors.As(err, &blocked):
		writeProductError(w, http.StatusConflict, ErrorModelCacheRetryBlocked, blocked.Detail, nil)
	case errors.Is(err, store.ErrStateChanged):
		writeProductError(w, http.StatusConflict, ErrorModelCacheRetryBlocked, "the copy changed while retrying; refresh and try again", nil)
	default:
		writeStoreErr(w, err)
	}
}
