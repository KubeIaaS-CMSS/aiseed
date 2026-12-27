package deployment

import (
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/planning"
	"aiseed.ai/aiseed/internal/server/store"
	"context"
)

// collectEvaluationRequestErrors runs every independent request rule in order.
// Some rules also normalize defaults; keep those effects before template and
// launch resolution, even when an earlier rule already found a field error.
func (s *Service) collectEvaluationRequestErrors(ctx context.Context, req *dto.DeployRequest, errs *evaluateFieldErrors) map[string][]string {
	errs.add("replicas", ValidateReplicaShape(req))
	errs.add("start_timeout_sec", ValidateStartTimeout(req))
	errs.add("container_resources", ValidateContainerResources(req))
	errs.add("health_check_threshold_sec", ValidateHealthCheckThreshold(req))
	_, pdErr := s.preparePDDeployRequestContext(ctx, req, "")
	errs.add(fieldPDPlacement, pdErr)
	_, placementErr := planning.ParsePlacement(req.Placement)
	errs.add("placement", placementErr)
	reqs, reqsErr := requestRequirements(req)
	if !errs.add("node_requirements", reqsErr) {
		errs.add("node_requirements", s.validateRequestNodesContext(ctx, req, reqs))
	}
	_, strategyErr := planning.PlacementStrategyOf(req.PlacementStrategy)
	errs.add("placement_strategy", strategyErr)
	return reqs
}

// evaluationLaunchRequest is the DTO boundary shared by the displayed plan
// and per-card eligibility. All command/platform facts are resolved afterward
// by planning; this layer never constructs Params or command fragments.
func evaluationLaunchRequest(env evaluatePlanEnv, node *store.Node) planning.LaunchRequest {
	req := env.request
	selection := snapshotTemplateSelection(env.selection, env.response.Image)
	selection.ExtraArgs = env.templateResidual
	return planning.LaunchRequest{
		StartTimeoutSec: req.StartTimeoutSec,
		Preview:         true, AllowUnresolvedImage: true, ExcludeDeploymentID: env.excludeDeployment, Engine: env.engine.Name(), Model: env.model, Node: node,
		Selection: selection, Placement: env.placement, Quick: env.quick, ExtraArgs: env.userExtraArgs,
		Topology:   planning.DistTopology{NNodes: max(req.NNodes, 1), Role: "standalone"},
		Source:     planning.LaunchSourceFromRequest(env.response.Image, env.requestOverrides, RequestResourceLayer(req)),
		ModelMount: env.modelMount, ComponentMounts: env.componentMounts,
		ServedName: env.servedName, Sleepable: req.Sleepable, PriorityScheduling: requestsPriorityScheduling(req), YieldPolicy: requestYield(req.YieldPolicy), ExplainHolders: true,
		MasterAddr: req.MasterAddr, MasterPort: req.MasterPort,
		VRAMLimitBytes: requestVRAMLimitBytes(req), PartitionBackend: req.PartitionBackend,
		RuntimeImageCached: env.nodeImageCached, APIContract: selection.APIContract,
		ModelRules: store.SourceRules{TenantID: env.model.TenantID, Pinned: store.StoragePins(req.NodeRequirements)},
	}
}
