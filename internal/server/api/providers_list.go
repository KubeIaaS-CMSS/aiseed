package api

import (
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/provider"
	"aiseed.ai/aiseed/internal/server/store"
	"net/http"
	"time"
)

func providerMatches(p store.Provider, states, categories map[string]bool) bool {
	category := string(provider.CategoryOf(p.Kind))
	if category == "" {
		category = string(providerCategoryOther)
	}
	return (len(states) == 0 || states[p.State]) && (len(categories) == 0 || categories[category])
}

func (a *apiHandlers) listProviders(w http.ResponseWriter, r *http.Request) {
	states, err := listValues(r, "state", []string{"valid", "invalid"})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	knownCategories := []string{string(providerCategoryOther)}
	for _, c := range provider.Categories() {
		knownCategories = append(knownCategories, string(c.ID))
	}
	categories, err := listValues(r, "category", knownCategories)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	ps, err := a.d.Store.ListProvidersForTenant(requestTenantID(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	type providerDTO struct {
		ID   uint   `json:"id"`
		Name string `json:"name"`
		Kind string `json:"kind"`
		// Category is derived from the kind on every read, never stored.
		Category      provider.Category `json:"category"`
		State         string            `json:"state"`
		InstanceCount int               `json:"instance_count"`
		// Resources are what the account's kind connects (provider.ResourcesOf).
		Resources []provider.KindResource `json:"resources"`
		// NodeCount is the compute nodes that joined through the account, on
		// its instances or through its clusters.
		NodeCount int `json:"node_count"`
		// SyncedAt is when the account's instances were last listed; absent before the first sync.
		SyncedAt  string `json:"synced_at,omitempty"`
		CreatedAt string `json:"created_at"`
		UpdatedAt string `json:"updated_at"`
	}
	// Every account's counts are read in two grouped queries, however many accounts and instances there are.
	instances, err := a.d.Store.AccountInstanceCountsForTenant(requestTenantID(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	// The same derivation as the node list's source filter, so "nodes joined" is what that filter lists.
	nodes, err := a.d.Store.NodeCountsByProvider()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]providerDTO, 0, len(ps))
	for _, p := range ps {
		if !providerMatches(p, states, categories) {
			continue
		}
		out = append(out, providerDTO{
			ID:            p.ID,
			Name:          p.Name,
			Kind:          p.Kind,
			Category:      provider.CategoryOf(p.Kind),
			State:         p.State,
			InstanceCount: instances[p.ID],
			Resources:     provider.ResourcesOf(p.Kind),
			NodeCount:     nodes[p.ID],
			SyncedAt:      syncedAt(p.SyncedAt),
			CreatedAt:     p.CreatedAt.UTC().Format(time.RFC3339),
			UpdatedAt:     p.UpdatedAt.UTC().Format(time.RFC3339),
		})
	}
	writeJSON(w, http.StatusOK, dto.NewList(out))
}

// getProvider exposes an explicit edit projection, never the credential object.
