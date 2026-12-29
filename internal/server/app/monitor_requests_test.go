package app

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/monitorapi"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/server/tracecontext"
	"aiseed.ai/aiseed/internal/server/uxrecord"
	"aiseed.ai/aiseed/internal/server/uxstore"
)

// TestRequestSourceReadsTheRequestStore drives the adapter over a real store
// and a real ux.db: records the gateway hands over come back as history,
// grids and coverage, a cursor ux.db did not issue maps to the monitor's
// bad-query error, and key names come from the API keys.
func TestRequestSourceReadsTheRequestStore(t *testing.T) {
	st, err := store.Open("file:app_request_source?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	dep, err := st.CreateDeployment(&store.Deployment{TenantID: appDefaultTenantID(t, st), Name: "chat", ServedName: "chat-served", State: "active"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateAPIKey("chat-app", 0); err != nil {
		t.Fatal(err)
	}
	keys, err := st.ListAPIKeys()
	if err != nil || len(keys) == 0 {
		t.Fatalf("keys = %v, %v", keys, err)
	}
	key := keys[len(keys)-1]
	var foreignTenant store.Tenant
	if err := st.DB().Create(&foreignTenant).Error; err != nil {
		t.Fatal(err)
	}
	foreignDep, err := st.CreateDeployment(&store.Deployment{TenantID: foreignTenant.ID, Name: "foreign", ServedName: "foreign-served", State: "active"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.CreateAPIKeyForTenant("foreign-key", 0, foreignTenant.ID)
	if err != nil {
		t.Fatal(err)
	}
	foreignKeys, err := st.ListAPIKeysForTenant(foreignTenant.ID)
	if err != nil || len(foreignKeys) == 0 {
		t.Fatalf("foreign keys = %v, %v", foreignKeys, err)
	}

	path := filepath.Join(t.TempDir(), "ux.db")
	ux, err := uxstore.Open(path, uxstore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	trace := tracecontext.NewTraceID(now)
	for i := range 3 {
		ux.Observe(uxrecord.Request{
			ID: "r" + string(rune('0'+i)), Trace: tracecontext.Span{Trace: trace}, ReceivedMS: now.Add(-time.Duration(i) * time.Minute).UnixMilli(),
			DeploymentID: dep.ID, APIKeyID: key.ID, Stream: true, Status: 200,
			DispatchMS: 1, FirstByteMS: 20, FirstThinkMS: uxrecord.Unknown, FirstAnswerMS: 30, LastChunkMS: 300, EndMS: 301,
			Usage: true, PromptTokens: 1000, CompletionTokens: 50, CachedTokens: 600, ReasoningTokens: uxrecord.Unknown,
			EngineQueueMS: uxrecord.Unknown, EnginePrefillMS: uxrecord.Unknown, EngineDecodeMS: uxrecord.Unknown, Weight: 1,
		})
	}
	ux.Observe(uxrecord.Request{
		ID: "foreign", Trace: tracecontext.Span{Trace: trace}, ReceivedMS: now.Add(-time.Minute).UnixMilli(),
		DeploymentID: foreignDep.ID, APIKeyID: foreignKeys[0].ID, Stream: true, Status: 200,
		DispatchMS: 1, FirstByteMS: 20, FirstThinkMS: uxrecord.Unknown, FirstAnswerMS: 30, LastChunkMS: 300, EndMS: 301,
		Usage: true, PromptTokens: 1000, CompletionTokens: 50, CachedTokens: 600, ReasoningTokens: uxrecord.Unknown,
		EngineQueueMS: uxrecord.Unknown, EnginePrefillMS: uxrecord.Unknown, EngineDecodeMS: uxrecord.Unknown, Weight: 1,
	})
	ux.ObserveRejection(uxrecord.Rejection{
		ID: "gw-1", ReceivedMS: now.Add(-2 * time.Minute).UnixMilli(), Path: "/v1/chat/completions",
		Stage: uxrecord.RejectionRouting, Code: "MODEL_NOT_FOUND", Status: http.StatusNotFound,
		APIKeyID: key.ID, UserID: 1, Source: uxrecord.SourceAPI, Weight: 1,
	})
	ux.ObserveRejection(uxrecord.Rejection{
		ID: "foreign-gw", ReceivedMS: now.Add(-2 * time.Minute).UnixMilli(), Path: "/v1/chat/completions",
		Stage: uxrecord.RejectionRouting, Code: "MODEL_NOT_FOUND", Status: http.StatusNotFound,
		APIKeyID: foreignKeys[0].ID, UserID: 1, Source: uxrecord.SourceAPI, Weight: 1,
	})
	// Close flushes; reopen to read what was written.
	if err := ux.Close(); err != nil {
		t.Fatal(err)
	}
	ux, err = uxstore.Open(path, uxstore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ux.Close() })

	liveCalls := 0
	live := func(id uint, limit int) uxrecord.LiveSnapshot {
		liveCalls++
		return uxrecord.LiveSnapshot{Waiting: int(id)}
	}
	src := newRequestSource(st, live, ux)
	ctx := auth.WithPrincipal(context.Background(), auth.Principal{TenantID: appDefaultTenantID(t, st)})

	if !src.DeploymentExists(ctx, dep.ID) {
		t.Fatal("DeploymentExists hid own deployment")
	}
	if got := src.Live(ctx, dep.ID, 10); got.Waiting != int(dep.ID) {
		t.Fatalf("live = %+v", got)
	}
	for _, refused := range []struct {
		ctx context.Context
		id  uint
	}{
		{ctx, foreignDep.ID},
		{ctx, dep.ID + 100},
		{ctx, 0},
		{context.Background(), dep.ID},
	} {
		if src.DeploymentExists(refused.ctx, refused.id) {
			t.Fatalf("DeploymentExists allowed out-of-scope id %d", refused.id)
		}
		if got := src.Live(refused.ctx, refused.id, 10); got.Waiting != 0 || len(got.Requests) != 0 {
			t.Fatalf("Live returned an out-of-scope snapshot: %+v", got)
		}
	}
	if liveCalls != 1 {
		t.Fatalf("gateway fetched %d live snapshots, want 1", liveCalls)
	}
	from, to := now.Add(-time.Hour).UnixMilli(), now.Add(time.Minute).UnixMilli()
	records, next, err := src.History(ctx, monitorapi.HistoryQuery{DeploymentID: dep.ID, FromMS: from, ToMS: to, Limit: 2})
	if err != nil || len(records) != 2 || next == "" || records[0].ID != "r0" {
		t.Fatalf("history = %+v next=%q err=%v", records, next, err)
	}
	if _, _, err := src.History(ctx, monitorapi.HistoryQuery{DeploymentID: dep.ID, Cursor: "not-a-cursor"}); !errors.Is(err, monitorapi.ErrBadHistoryQuery) {
		t.Fatalf("bad cursor err = %v", err)
	}
	cells, err := src.Grid(ctx, dep.ID, uxrecord.GridIO, from, to)
	if err != nil || len(cells) != 1 || cells[0].N != 3 {
		t.Fatalf("io grid = %+v, %v", cells, err)
	}
	// deploymentID=0 is the tenant aggregate, not a platform aggregate: the
	// foreign deployment has one request in ux.db but must not affect the grid.
	aggregateCells, err := src.Grid(ctx, 0, uxrecord.GridIO, from, to)
	if err != nil || len(aggregateCells) != 1 || aggregateCells[0].N != 3 {
		t.Fatalf("tenant aggregate grid = %+v, %v", aggregateCells, err)
	}
	total, withUsage, withCache, err := src.Coverage(ctx, 0, from, to)
	if err != nil || total != 3 || withUsage != 3 || withCache != 3 {
		t.Fatalf("coverage = %d %d %d, %v", total, withUsage, withCache, err)
	}
	foreignCells, err := src.Grid(ctx, foreignDep.ID, uxrecord.GridIO, from, to)
	if err != nil || len(foreignCells) != 0 {
		t.Fatalf("foreign grid = %+v, %v", foreignCells, err)
	}
	foreignTotal, foreignUsage, foreignCache, err := src.Coverage(ctx, foreignDep.ID, from, to)
	if err != nil || foreignTotal != 0 || foreignUsage != 0 || foreignCache != 0 {
		t.Fatalf("foreign coverage = %d %d %d, %v", foreignTotal, foreignUsage, foreignCache, err)
	}

	// Lookup finds the trace across deployments and a request by id; a
	// window the store refuses maps to the monitor's bad-query error.
	found, err := src.Lookup(ctx, monitorapi.LookupQuery{TraceID: trace, FromMS: from, ToMS: to})
	if err != nil || len(found) != 3 || found[0].ID != "r0" || found[0].Trace.Trace != trace {
		t.Fatalf("lookup = %+v, %v", found, err)
	}
	foreignFound, err := src.Lookup(ctx, monitorapi.LookupQuery{RequestID: "foreign", FromMS: from, ToMS: to})
	if err != nil || len(foreignFound) != 0 {
		t.Fatalf("foreign request lookup = %+v, %v", foreignFound, err)
	}
	found, err = src.Lookup(ctx, monitorapi.LookupQuery{RequestID: "r2", FromMS: from, ToMS: to})
	if err != nil || len(found) != 1 || found[0].ID != "r2" {
		t.Fatalf("lookup by id = %+v, %v", found, err)
	}
	if _, err := src.Lookup(ctx, monitorapi.LookupQuery{RequestID: "r2"}); !errors.Is(err, monitorapi.ErrBadHistoryQuery) {
		t.Fatalf("lookup without a window err = %v", err)
	}
	refused, err := src.LookupRejections(ctx, monitorapi.LookupQuery{RequestID: "gw-1", FromMS: from, ToMS: to})
	if err != nil || len(refused) != 1 {
		t.Fatalf("rejection lookup = %+v, %v", refused, err)
	}
	want := uxrecord.Rejection{
		ID: "gw-1", ReceivedMS: now.Add(-2 * time.Minute).UnixMilli(), Path: "/v1/chat/completions",
		Stage: uxrecord.RejectionRouting, Code: "MODEL_NOT_FOUND", Status: http.StatusNotFound,
		APIKeyID: key.ID, UserID: 1, Source: uxrecord.SourceAPI, Weight: 1,
	}
	if refused[0] != want {
		t.Fatalf("rejection round trip = %+v, want %+v", refused[0], want)
	}
	foreignRefused, err := src.LookupRejections(ctx, monitorapi.LookupQuery{RequestID: "foreign-gw", FromMS: from, ToMS: to})
	if err != nil || len(foreignRefused) != 0 {
		t.Fatalf("foreign rejection lookup = %+v, %v", foreignRefused, err)
	}
	if _, err := src.LookupRejections(ctx, monitorapi.LookupQuery{TraceID: trace, FromMS: from, ToMS: to}); !errors.Is(err, monitorapi.ErrBadHistoryQuery) {
		t.Fatalf("rejection trace lookup err = %v", err)
	}
	if _, err := src.LookupRejections(ctx, monitorapi.LookupQuery{RequestID: "gw-1"}); !errors.Is(err, monitorapi.ErrBadHistoryQuery) {
		t.Fatalf("rejection lookup without a window err = %v", err)
	}
	// A live deployment by its served name, a deleted one by the name it
	// left, marked deleted; one neither knows is left out.
	gone, err := st.CreateDeployment(&store.Deployment{TenantID: appDefaultTenantID(t, st), Name: "old", ServedName: "old-served", State: "active"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteDeployment(gone.ID); err != nil {
		t.Fatal(err)
	}
	got := src.DeploymentNames(ctx, []uint{dep.ID, gone.ID, foreignDep.ID, dep.ID + 100})
	if len(got) != 2 || got[dep.ID] != (monitorapi.DeploymentName{Name: "chat-served"}) || got[gone.ID] != (monitorapi.DeploymentName{Name: "old-served", Deleted: true}) {
		t.Fatalf("deployment names = %v", got)
	}

	names := src.KeyNames(ctx)
	if names[key.ID] != "chat-app" {
		t.Fatalf("names = %v", names)
	}
	// Names are cached for the TTL: a new key shows up only after it.
	if _, err := st.CreateAPIKey("batch", 0); err != nil {
		t.Fatal(err)
	}
	if len(src.KeyNames(ctx)) != len(names) {
		t.Fatal("names refreshed before the TTL")
	}
	src.namesAt = time.Time{}
	if len(src.KeyNames(ctx)) != len(names)+1 {
		t.Fatal("names not refreshed after the TTL")
	}
	foreignCtx := auth.WithPrincipal(context.Background(), auth.Principal{TenantID: foreignTenant.ID})
	foreignNames := src.KeyNames(foreignCtx)
	if foreignNames[key.ID] != "" || foreignNames[foreignKeys[0].ID] != "foreign-key" {
		t.Fatalf("foreign key names = %v", foreignNames)
	}
}

func TestRequestSourceRejectsMissingTenantContext(t *testing.T) {
	st, err := store.Open("file:app_request_source_missing_tenant?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	source := newRequestSource(st, nil, nil)
	if _, err := source.allowedDeployments(context.Background()); !errors.Is(err, store.ErrTenantContextRequired) {
		t.Fatalf("missing tenant context error = %v", err)
	}
	if _, err := source.filterRejections(context.Background(), []uxrecord.Rejection{{ID: "foreign"}}); !errors.Is(err, store.ErrTenantContextRequired) {
		t.Fatalf("unscoped rejection filtering error = %v", err)
	}
	if _, err := source.filterRequests(context.Background(), []uxrecord.Request{{ID: "foreign"}}); !errors.Is(err, store.ErrTenantContextRequired) {
		t.Fatalf("unscoped request filtering error = %v", err)
	}
}
