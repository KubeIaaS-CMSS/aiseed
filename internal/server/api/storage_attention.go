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
	rows, err := a.d.Store.ListStorages()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	nodes, _ := a.d.Store.NodesForStorageStatus()
	out := make([]dto.Storage, 0, len(rows))
	for i := range rows {
		item := a.storageDTO(&rows[i], nodes, false)
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, dto.NewList(out))
}

// A problem filter requires complete status facts: a failed read cannot be
// represented as a successful empty result. Load the same batched inputs used
// by Dashboard and evaluate its shared projection before enriching matches.
func (a *apiHandlers) listProblemStorages(w http.ResponseWriter, r *http.Request) {
	facts, err := a.d.Store.StorageStatusFacts()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]dto.Storage, 0, len(facts.Storages))
	for i := range facts.Storages {
		row := &facts.Storages[i]
		status := dto.Storage{Nodes: dto.StorageNodes{Problems: []dto.StorageNodeStatus{}}}
		a.fillStorageNodeStatuses(&status, row, facts.Nodes, facts.Targets[row.ID], facts.States[row.ID], false)
		if storageHasProblems(status) {
			out = append(out, a.storageDTOWithFacts(row, facts.Nodes, facts.Targets[row.ID], facts.States[row.ID], false))
		}
	}
	writeJSON(w, http.StatusOK, dto.NewList(out))
}
