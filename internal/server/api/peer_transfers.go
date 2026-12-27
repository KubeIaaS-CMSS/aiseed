package api

import (
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"aiseed.ai/aiseed/internal/server/api/dto"
)

type peerTransferSnapshots interface {
	PeerTransferSnapshotDTO() dto.PeerTransferSnapshot
}

type peerTransferSnapshotFor interface {
	PeerTransferSnapshotForDTO(string) dto.PeerTransferSnapshot
}

func (a *apiHandlers) peerTransferSnapshot(w http.ResponseWriter, r *http.Request) {
	ctx, ok := a.requirePlatformAuditContext(w, r, 0)
	if !ok {
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeProductError(w, http.StatusBadRequest, ErrorPeerTransferQueryInvalid, "use one non-empty transfer_id of at most 128 characters", nil)
		return
	}
	id := ""
	for key, values := range query {
		switch key {
		case "transfer_id":
			if len(values) != 1 || values[0] == "" || utf8.RuneCountInString(values[0]) > 128 {
				writeProductError(w, http.StatusBadRequest, ErrorPeerTransferQueryInvalid, "use one non-empty transfer_id of at most 128 characters", nil)
				return
			}
			id = values[0]
		case "reason":
			if len(values) != 1 || strings.TrimSpace(values[0]) == "" || len(values[0]) > 512 || strings.TrimSpace(values[0]) != ctx.Reason {
				writeProductError(w, http.StatusBadRequest, ErrorPeerTransferQueryInvalid, "provide one access reason of at most 512 characters", nil)
				return
			}
		default:
			writeProductError(w, http.StatusBadRequest, ErrorPeerTransferQueryInvalid, "use one non-empty transfer_id of at most 128 characters", nil)
			return
		}
	}
	source, ok := a.d.NodeStreams.(peerTransferSnapshots)
	if !ok {
		writeProductError(w, http.StatusServiceUnavailable, ErrorPeerTransferObservationUnavailable, "peer transfer observations are unavailable", nil)
		return
	}
	var snapshot dto.PeerTransferSnapshot
	if filtered, ok := source.(peerTransferSnapshotFor); id != "" && ok {
		snapshot = filtered.PeerTransferSnapshotForDTO(id)
	} else {
		snapshot = source.PeerTransferSnapshotDTO()
	}
	if id != "" {
		selected := make([]dto.PeerTransferObservation, 0, 1)
		for _, item := range snapshot.Active {
			if item.TransferID == id {
				selected = append(selected, item)
			}
		}
		snapshot.Active = selected
	}
	resourceID := "*"
	if id != "" {
		resourceID = id
	}
	if err := a.appendPlatformAudit(r, ctx, "platform.peer_transfer.read", "peer_transfer", resourceID, "OK", map[string]any{
		"active_count":  snapshot.ActiveRelayCount,
		"waiting_count": snapshot.RateWaitingCount,
		"selected":      id != "",
	}); err != nil {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
}
