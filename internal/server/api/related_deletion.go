package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"aiseed.ai/aiseed/internal/server/messages"
)

func relatedDeletionIDs(r *http.Request) ([]uint, error) {
	values, present := r.URL.Query()["cascade_deployment_ids"]
	if !present {
		return nil, nil
	}
	if len(values) != 1 || values[0] == "" {
		return nil, errors.New("invalid related deployment IDs")
	}
	parts := strings.Split(values[0], ",")
	if len(parts) > relatedDeletionLimit() {
		return nil, errors.New("too many related deployments")
	}
	ids := make([]uint, 0, len(parts))
	seen := map[uint]bool{}
	for _, part := range parts {
		id, err := strconv.ParseUint(part, 10, strconv.IntSize)
		if err != nil || id == 0 || seen[uint(id)] {
			return nil, errors.New("invalid related deployment IDs")
		}
		seen[uint(id)] = true
		ids = append(ids, uint(id))
	}
	return ids, nil
}
func writeRelatedDeletionInputError(w http.ResponseWriter) {
	writeProductError(w, http.StatusBadRequest, messages.ErrorRelatedDeploymentIDsInvalid, "cascade_deployment_ids must be a single list of 1 to 100 distinct positive IDs", nil)
}
func writeRelatedDeletionChanged(w http.ResponseWriter) {
	writeProductError(w, http.StatusConflict, messages.ErrorRelatedDeploymentChanged, "The selected deployments changed or cannot be deleted. Reload the deletion preview and confirm again.", nil)
}
