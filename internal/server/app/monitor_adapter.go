package app

import (
	"time"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/deployment"
	"aiseed.ai/aiseed/internal/server/healthcheck"
	"aiseed.ai/aiseed/internal/server/monitor"
	"aiseed.ai/aiseed/internal/server/monitoradapter"
	"aiseed.ai/aiseed/internal/server/monitorapi"
	"aiseed.ai/aiseed/internal/server/planning"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/server/tsdb"
)

// The monitor adapter lives in its own package; these are the app wiring
// names the assembly and its tests use.
type monitorInventoryAdapter = monitoradapter.InventoryAdapter
type monitorService = monitoradapter.Service

func newMonitorAPIService(st *store.Store, ts tsdb.Store, now func() time.Time, requests monitorapi.RequestSource, health func(uint) healthcheck.Health, preparation deployment.ModelPreparation) *monitorapi.Service {
	return monitoradapter.New(st, ts, now, requests, health, preparation, "")
}

func newMonitorAPIServiceOn(lists *deployment.Lists, st *store.Store, ts tsdb.Store, metricsSource string, now func() time.Time, requests monitorapi.RequestSource, health func(uint) healthcheck.Health, preparation deployment.ModelPreparation, online func(string) bool) *monitorapi.Service {
	return monitoradapter.NewOn(lists, st, ts, now, requests, health, preparation, online, metricsSource)
}

func pdPlacement(raw string) *planning.PDPlacement { return monitoradapter.PDPlacement(raw) }

func desiredState(raw string) (proto.InstanceDesiredState, bool) {
	return monitoradapter.DesiredState(raw)
}
func deploymentTensorParallel(engine string, instances []store.Instance) int {
	return monitoradapter.DeploymentTensorParallel(engine, instances)
}
func instanceRef(i *store.Instance, nodeUUIDByID map[uint]string) monitor.InstanceRef {
	return monitoradapter.InstanceRef(i, nodeUUIDByID)
}
func deploymentRef(d *store.Deployment, instances []store.Instance) monitor.DeploymentRef {
	return monitoradapter.DeploymentRef(d, instances)
}
