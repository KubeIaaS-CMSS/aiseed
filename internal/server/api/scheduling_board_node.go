package api

import (
	"context"
	"errors"
	"net/http"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/store"
)

// schedulingBoardNode answers GET /scheduling/board?node=<uuid>: the board of
// one node - each GPU with its holders - as a one-row page, and none of the
// fleet-wide lists. It reads that node and its instances only, so opening one
// node of a large fleet costs the same as on a small one.
func (a *apiHandlers) schedulingBoardNode(w http.ResponseWriter, ctx context.Context, uuid string) {
	if _, err := a.nodeForContext(ctx, uuid, store.GrantActionRead); err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	node, err := a.d.Store.NodeWithGPUs(uuid)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	nameOf, levelOf := a.deploymentLabels(ctx)
	online := node.State == store.NodeStateOnline
	if a.d.Online != nil {
		online = a.d.Online(node.UUID)
	}
	writeJSON(w, http.StatusOK, dto.SchedulingBoard{
		Nodes:   dto.ListPage[dto.BoardNode]{Items: []dto.BoardNode{a.boardNode(node, online, nameOf, levelOf)}, Page: 1, PageSize: 1, Total: 1},
		Pending: []dto.BoardPending{}, WaitingWakes: []dto.BoardWaitingWake{}, Upcoming: []dto.BoardUpcomingAction{},
	})
}
