package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/store"
)

// nodeStatusWindow bounds how often one stream forwards routine node status
// reports. Every agent reports once a minute, so a thousand nodes would
// otherwise make each open page refetch its lists many times a second; the
// first report in a window goes out at once and the rest collapse into one
// event at the window's end. Other node changes are never held back.
var nodeStatusWindow = 5 * time.Second

// streamAuthRecheck is how often an open stream re-checks its login for what
// no bus event announces: a login that expires, and one revoked by another
// process (reset-password). Revocations made through this server's store are
// announced and cut the stream before its next event.
var streamAuthRecheck = time.Second

// events streams change notifications to the UI over Server-Sent Events.
// The UI re-fetches affected resources on each event (events carry no payload),
// which keeps the stream tiny and the client logic idempotent.
func (a *apiHandlers) events(w http.ResponseWriter, r *http.Request) {
	if !a.managementStreamAllowed(r, false) {
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, errStreamingUnsupported)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	sub := a.d.Bus.Subscribe(128) // all topics
	defer sub.Close()

	// Prime the client so it does an initial fetch on connect.
	writeSSE(w, "node", map[string]string{"reason": "connected"})
	fl.Flush()

	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	authTicker := time.NewTicker(streamAuthRecheck)
	defer authTicker.Stop()
	var lastStatus time.Time
	var statusFlush <-chan time.Time

	for {
		select {
		case <-r.Context().Done():
			return
		case <-authTicker.C:
			// The clock catches what no event here announces: a login
			// that expires, and one revoked by another process (reset-password).
			if !a.managementStreamAllowed(r, false) {
				return
			}
		case ev := <-sub.C():
			// Only a change to a login can revoke this one: re-reading it
			// for every other change made the session table's read rate the
			// fleet's change rate times the open consoles.
			if ev.Topic == "management-session" {
				if !a.managementStreamAllowed(r, false) {
					return
				}
				continue
			}
			if !a.eventVisibleToTenant(r, ev) {
				continue
			}
			if ev.Topic == "node" && ev.Reason == store.NodeChangeStatus {
				if statusFlush != nil {
					continue
				}
				if wait := nodeStatusWindow - time.Since(lastStatus); wait > 0 {
					statusFlush = time.After(wait)
					continue
				}
				lastStatus = time.Now().UTC()
			}
			writeSSE(w, ev.Topic, map[string]string{"key": ev.Key, "reason": ev.Reason})
			fl.Flush()
		case <-statusFlush:
			// The held reports name several nodes; the event carries none.
			statusFlush = nil
			lastStatus = time.Now().UTC()
			writeSSE(w, "node", map[string]string{"key": "", "reason": store.NodeChangeStatus})
			fl.Flush()
		case <-ticker.C:
			// Keepalive comment frame.
			_, _ = w.Write([]byte(": ping\n\n"))
			fl.Flush()
		}
	}
}

// eventVisibleToTenant keeps the notification stream inside the selected
// tenant. Bus events intentionally carry only topic/key/reason, so the stream
// resolves the small resource identity at the boundary before forwarding it.
// Unknown topics are suppressed for tenant sessions; a later ordinary poll
// still refreshes the page without leaking a resource identifier.
func (a *apiHandlers) eventVisibleToTenant(r *http.Request, ev bus.Event) bool {
	tenantID := requestTenantID(r.Context())
	if tenantID == 0 || a.d.Store == nil {
		return false
	}
	id, _ := strconv.ParseUint(ev.Key, 10, 32)
	switch ev.Topic {
	case "deployment":
		if _, err := a.d.Store.GetDeploymentForTenant(uint(id), tenantID); err == nil {
			return true
		}
		// A delete event may arrive after the live row is gone. Resolve the
		// tombstone inside the active tenant before forwarding it; treating a
		// globally missing row as visible would leak another tenant's ID.
		_, err := a.d.Store.DeletedDeploymentForTenant(uint(id), tenantID)
		return err == nil
	case "instance":
		if _, err := a.d.Store.InstanceByUUIDForTenant(ev.Key, tenantID); err == nil {
			return true
		}
		return false
	case "model", "inference-template":
		if ev.Topic == "inference-template" {
			return true
		}
		if _, err := a.d.Store.GetModelForTenant(uint(id), tenantID); err == nil {
			return true
		}
		return false
	case "benchmark":
		if _, err := a.d.Store.GetBenchmarkRunForTenant(uint(id), tenantID); err == nil {
			return true
		}
		return false
	case "provider":
		if _, err := a.d.Store.GetProviderForTenant(uint(id), tenantID); err == nil {
			return true
		}
		return false
	case "ai":
		if _, err := a.d.Store.AIConfigByIDForTenant(uint(id), tenantID); err == nil {
			return true
		}
		return false
	case "storage", store.StorageCacheTopic:
		if _, err := a.d.Store.StorageByIDForTenant(uint(id), tenantID); err == nil {
			return true
		}
		return false
	case "node":
		// Node events carry the node UUID. A tenant may receive a refresh only
		// when its active grant exposes that node; forwarding the UUID for every
		// node would disclose another tenant's inventory through the SSE stream.
		_, err := a.d.Store.NodeWithGPUsForTenant(ev.Key, tenantID, store.GrantActionRead)
		return err == nil
	case "management-session", "setting", "pull-settings", "inference_catalog":
		return true
	default:
		return false
	}
}

func writeSSE(w http.ResponseWriter, event string, data any) {
	b, _ := json.Marshal(data)
	_, _ = w.Write([]byte("event: " + event + "\ndata: "))
	_, _ = w.Write(b)
	_, _ = w.Write([]byte("\n\n"))
}
