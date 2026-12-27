package api

import (
	"net/http"

	"aiseed.ai/aiseed/internal/server/api/dto"
)

func (a *apiHandlers) listStorages(w http.ResponseWriter, r *http.Request) {
	filter, err := listValues(r, "attention", []string{"problem"})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if len(filter) > 0 {
		a.listProblemStorages(w, r)
		return
	}
	rows, err := a.storagesForRequest(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	nodes, _ := a.d.Store.NodesForStorageStatus()
	out := make([]dto.Storage, 0, len(rows))
	for i := range rows {
		item := a.storageDTOForTenant(&rows[i], nodes, false, requestTenantID(r.Context()))
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, dto.NewList(out))
}

// A problem filter requires complete status facts: a failed read cannot be
// represented as a successful empty result. Load the same batched inputs used
// by Dashboard and evaluate its shared projection before enriching matches.
