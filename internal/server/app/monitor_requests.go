package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/monitorapi"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/server/uxrecord"
	"aiseed.ai/aiseed/internal/server/uxstore"
)

// requestSource is monitorapi.RequestSource over the gateway's in-flight
// table and the request store (ux.db).
type requestSource struct {
	store *store.Store
	live  func(deploymentID uint, limit int) uxrecord.LiveSnapshot
	ux    *uxstore.Store
	now   func() time.Time

	mu          sync.Mutex
	names       map[uint]string
	namesAt     time.Time
	namesTenant uint
	namesTTL    time.Duration
}

// keyNamesTTL bounds how stale a renamed key's name may show in the request
// view, which a browser polls every few seconds.
const keyNamesTTL = 10 * time.Second

func newRequestSource(st *store.Store, live func(uint, int) uxrecord.LiveSnapshot, ux *uxstore.Store) *requestSource {
	return &requestSource{store: st, live: live, ux: ux, now: time.Now, namesTTL: keyNamesTTL}
}

func (s *requestSource) DeploymentExists(ctx context.Context, id uint) bool {
	return s.deploymentAllowed(ctx, id)
}

func (s *requestSource) Live(ctx context.Context, deploymentID uint, limit int) uxrecord.LiveSnapshot {
	if !s.deploymentAllowed(ctx, deploymentID) {
		return uxrecord.LiveSnapshot{}
	}
	return s.live(deploymentID, limit)
}

func (s *requestSource) History(ctx context.Context, q monitorapi.HistoryQuery) ([]uxrecord.Request, string, error) {
	if !s.deploymentAllowed(ctx, q.DeploymentID) {
		return []uxrecord.Request{}, "", nil
	}
	records, next, err := s.ux.Requests(ctx, uxstore.RequestQuery{
		DeploymentID: q.DeploymentID, FromMS: q.FromMS, ToMS: q.ToMS,
		APIKeyID: q.APIKeyID, InstanceUUID: q.InstanceUUID, PriorityClass: q.PriorityClass, Results: q.Results,
		MinEndMS: q.MinEndMS, MaxEndMS: q.MaxEndMS, MinTTFTMS: q.MinTTFTMS, MaxTTFTMS: q.MaxTTFTMS, Limit: q.Limit, Cursor: q.Cursor,
	})
	if errors.Is(err, uxstore.ErrBadQuery) {
		return nil, "", fmt.Errorf("%w: %w", monitorapi.ErrBadHistoryQuery, err)
	}
	return records, next, err
}

func (s *requestSource) Grid(ctx context.Context, deploymentID uint, kind string, fromMS, toMS int64) ([]uxrecord.Cell, error) {
	allowed, err := s.allowedDeployments(ctx)
	if err != nil {
		return nil, err
	}
	if deploymentID != 0 {
		if _, ok := allowed[deploymentID]; !ok {
			return []uxrecord.Cell{}, nil
		}
		return s.ux.Grid(ctx, uxstore.GridQuery{DeploymentID: deploymentID, Kind: kind, FromMS: fromMS, ToMS: toMS})
	}
	if len(allowed) == 0 {
		return []uxrecord.Cell{}, nil
	}
	merged := map[[2]int]int64{}
	for id := range allowed {
		cells, err := s.ux.Grid(ctx, uxstore.GridQuery{DeploymentID: id, Kind: kind, FromMS: fromMS, ToMS: toMS})
		if err != nil {
			return nil, err
		}
		for _, cell := range cells {
			merged[[2]int{cell.X, cell.Y}] += cell.N
		}
	}
	out := make([]uxrecord.Cell, 0, len(merged))
	for key, n := range merged {
		out = append(out, uxrecord.Cell{X: key[0], Y: key[1], N: n})
	}
	slices.SortFunc(out, func(a, b uxrecord.Cell) int {
		if a.X != b.X {
			return cmp.Compare(a.X, b.X)
		}
		return cmp.Compare(a.Y, b.Y)
	})
	return out, nil
}

func (s *requestSource) Coverage(ctx context.Context, deploymentID uint, fromMS, toMS int64) (int64, int64, int64, error) {
	allowed, err := s.allowedDeployments(ctx)
	if err != nil {
		return 0, 0, 0, err
	}
	if deploymentID != 0 {
		if _, ok := allowed[deploymentID]; !ok {
			return 0, 0, 0, nil
		}
		c, err := s.ux.Coverage(ctx, deploymentID, fromMS, toMS)
		return c.Total, c.WithUsage, c.WithCache, err
	}
	if len(allowed) == 0 {
		return 0, 0, 0, nil
	}
	var total, usage, cache int64
	for id := range allowed {
		c, err := s.ux.Coverage(ctx, id, fromMS, toMS)
		if err != nil {
			return 0, 0, 0, err
		}
		total, usage, cache = total+c.Total, usage+c.WithUsage, cache+c.WithCache
	}
	return total, usage, cache, nil
}

func (s *requestSource) Latency(ctx context.Context, deploymentID uint, fromMS, toMS int64) (uxrecord.LatencySums, error) {
	if !s.deploymentAllowed(ctx, deploymentID) {
		return uxrecord.LatencySums{}, nil
	}
	return s.ux.Latency(ctx, deploymentID, fromMS, toMS)
}

func (s *requestSource) Lookup(ctx context.Context, q monitorapi.LookupQuery) ([]uxrecord.Request, error) {
	allowed, err := s.allowedDeployments(ctx)
	if err != nil {
		return nil, err
	}
	records, err := s.ux.Lookup(ctx, uxstore.LookupQuery{TraceID: q.TraceID, RequestID: q.RequestID, FromMS: q.FromMS, ToMS: q.ToMS, Limit: q.Limit, DeploymentIDs: mapKeys(allowed)})
	if errors.Is(err, uxstore.ErrBadQuery) {
		return nil, fmt.Errorf("%w: %w", monitorapi.ErrBadHistoryQuery, err)
	}
	filtered, filterErr := s.filterRequests(ctx, records)
	if filterErr != nil {
		return nil, filterErr
	}
	return filtered, err
}

func (s *requestSource) LookupRejections(ctx context.Context, q monitorapi.LookupQuery) ([]uxrecord.Rejection, error) {
	keys, err := s.allowedAPIKeys(ctx)
	if err != nil {
		return nil, err
	}
	records, err := s.ux.LookupRejections(ctx, uxstore.LookupQuery{TraceID: q.TraceID, RequestID: q.RequestID, FromMS: q.FromMS, ToMS: q.ToMS, Limit: q.Limit, APIKeyIDs: mapKeys(keys)})
	if errors.Is(err, uxstore.ErrBadQuery) {
		return nil, fmt.Errorf("%w: %w", monitorapi.ErrBadHistoryQuery, err)
	}
	filtered, filterErr := s.filterRejections(ctx, records)
	if filterErr != nil {
		return nil, filterErr
	}
	return filtered, err
}

func (s *requestSource) allowedAPIKeys(ctx context.Context) (map[uint]struct{}, error) {
	principal, ok := auth.PrincipalFromContext(ctx)
	if !ok || principal.TenantID == 0 {
		return nil, store.ErrTenantContextRequired
	}
	keys, err := s.store.ListAPIKeysForTenant(principal.TenantID)
	if err != nil {
		return nil, err
	}
	out := make(map[uint]struct{}, len(keys))
	for _, key := range keys {
		out[key.ID] = struct{}{}
	}
	return out, nil
}

func mapKeys[T comparable](in map[T]struct{}) []T {
	out := make([]T, 0, len(in))
	for key := range in {
		out = append(out, key)
	}
	return out
}

func (s *requestSource) deploymentAllowed(ctx context.Context, id uint) bool {
	principal, ok := auth.PrincipalFromContext(ctx)
	if !ok || principal.TenantID == 0 || id == 0 {
		return false
	}
	_, err := s.store.GetDeploymentForTenant(id, principal.TenantID)
	return err == nil
}

func (s *requestSource) allowedDeployments(ctx context.Context) (map[uint]struct{}, error) {
	principal, ok := auth.PrincipalFromContext(ctx)
	if !ok || principal.TenantID == 0 {
		return nil, store.ErrTenantContextRequired
	}
	rows, err := s.store.ListDeploymentsForTenant(principal.TenantID)
	if err != nil {
		return nil, err
	}
	out := make(map[uint]struct{}, len(rows))
	for _, row := range rows {
		out[row.ID] = struct{}{}
	}
	return out, nil
}

func (s *requestSource) filterRequests(ctx context.Context, rows []uxrecord.Request) ([]uxrecord.Request, error) {
	allowed, err := s.allowedDeployments(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]uxrecord.Request, 0, len(rows))
	for _, row := range rows {
		if _, ok := allowed[row.DeploymentID]; ok {
			out = append(out, row)
		}
	}
	return out, nil
}

func (s *requestSource) filterRejections(ctx context.Context, rows []uxrecord.Rejection) ([]uxrecord.Rejection, error) {
	allowed, err := s.allowedAPIKeys(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]uxrecord.Rejection, 0, len(rows))
	for _, row := range rows {
		if row.APIKeyID != 0 {
			if _, ok := allowed[row.APIKeyID]; ok {
				out = append(out, row)
			}
		}
	}
	return out, nil
}

// DeploymentNames names the deployments of a lookup's requests (a handful)
// by their served name, in one read: a deleted one by the name it left. A
// failed read names none, as for deployments deleted before names were
// kept.
func (s *requestSource) DeploymentNames(ctx context.Context, ids []uint) map[uint]monitorapi.DeploymentName {
	out := make(map[uint]monitorapi.DeploymentName, len(ids))
	principal, ok := auth.PrincipalFromContext(ctx)
	if !ok || principal.TenantID == 0 {
		return out
	}
	names, err := s.store.DeploymentNamesForTenant(ids, principal.TenantID)
	if err != nil {
		return out
	}
	for id, n := range names {
		name := n.ServedName
		if name == "" {
			name = n.Name
		}
		out[id] = monitorapi.DeploymentName{Name: name, Deleted: n.Deleted}
	}
	return out
}

// KeyNames names API keys by id, from a list refreshed at most every
// namesTTL. A failed refresh keeps the previous names.
func (s *requestSource) KeyNames(ctx context.Context) map[uint]string {
	principal, ok := auth.PrincipalFromContext(ctx)
	if !ok || principal.TenantID == 0 {
		return map[uint]string{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.names != nil && s.namesTenant == principal.TenantID && s.now().Sub(s.namesAt) < s.namesTTL {
		return s.names
	}
	keys, err := s.store.ListAPIKeysForTenant(principal.TenantID)
	if err != nil {
		if s.names == nil || s.namesTenant != principal.TenantID {
			return map[uint]string{}
		}
		return s.names
	}
	names := make(map[uint]string, len(keys))
	for _, key := range keys {
		names[key.ID] = key.Name
	}
	s.names, s.namesAt, s.namesTenant = names, s.now(), principal.TenantID
	return names
}

// flushRequestSinks makes a stopped Run's last requests visible while keeping
// the databases and fixed adapters available for another Run.
func (a *App) flushRequestSinks() {
	if a.ops != nil {
		a.ops.finalFlush()
	}
	if a.obs != nil && a.obs.UX() != nil {
		if err := a.obs.UX().Sync(); err != nil {
			a.log.Warn("request store flush failed", "err", err)
		}
	}
}

// openRequestSinks registers ownership as each long-lived sink is opened, so
// New's deferred Close also handles partial construction failures.
func (a *App) openRequestSinks(readPrivateHosts func() []string) error {
	a.telemetry = newTelemetryWithPrivateHosts(a.store, readPrivateHosts)
	a.proxy.SetTraceSampler(a.telemetry.exporter.Sample)
	var err error
	a.ops, err = newOpsStats(a.cfg.DataDir, a.cfg.MetricsRetention, a.store, a.obs, a.victoria, a.log)
	if err != nil {
		return err
	}
	a.proxy.SetRequestSink(requestSink(a.obs.UX().Observe, a.ops.observeRequest, a.telemetry.exporter))
	a.proxy.SetRejectionSink(a.obs.UX().ObserveRejection)
	// The metrics mirror opens after ops so the onSamples chain lists the
	// long-term statistics first; both are non-blocking consumers.
	a.startMetricsForward()
	a.startLogsStorage()
	return nil
}
