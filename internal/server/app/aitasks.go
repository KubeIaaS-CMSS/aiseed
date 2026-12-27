package app

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"aiseed.ai/aiseed/internal/accelerator"
	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/aihelper"
	"aiseed.ai/aiseed/internal/server/outbound"
	"aiseed.ai/aiseed/internal/server/planning"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/server/uxrecord"
)

// preparedAsk is one prepared ask: the endpoint's runner and the laid-out
// conversation.
type preparedAsk struct {
	internal bool
	runner   *aihelper.Runner
	messages []aihelper.Message
}

// seedLines bound what a deployment or node seed lists; the tools page
// through the rest.
const (
	seedInstances = 20
	seedNodeLogs  = 20
)

// prepare turns a request into a conversation: the task's system prompt, the
// seed the server gathers for its subject, the thread so far, the question.
// On a first turn the question is folded into the seed; on a follow-up the
// seed stays the task's own and the question comes after the thread.
func (a *aiService) prepare(req aihelper.AskRequest) (preparedAsk, error) {
	tenantID := req.TenantID
	if tenantID == 0 {
		return preparedAsk{}, store.ErrTenantContextRequired
	}
	var cfg *store.AIConfig
	var err error
	if req.ConfigID != 0 {
		cfg, err = a.store.AIConfigByIDForTenant(req.ConfigID, tenantID)
	} else {
		cfg, err = a.store.DefaultAIConfigForTenant(tenantID)
		if errors.Is(err, store.ErrNotFound) {
			return preparedAsk{}, errNoAI
		}
	}
	if err != nil {
		return preparedAsk{}, err
	}
	client, err := a.aiClient(cfg, req)
	if err != nil {
		return preparedAsk{}, err
	}
	if req.Question == "" && len(req.Images) > 0 {
		req.Question = aihelper.ImageOnlyQuestion
	}
	inSeed, after := req.Question, ""
	if len(req.History) > 0 {
		inSeed, after = "", req.Question
	}
	system, seed, err := a.seed(tenantID, req.Task, req.Target, inSeed)
	if err != nil {
		return preparedAsk{}, err
	}
	prompt := aihelper.WithPlatformReading(system, time.Now())
	if req.Task == aihelper.TaskNodeHealth {
		prompt += aihelper.NodeHealthClose
	}
	messages := aihelper.Conversation(aihelper.WithResponseLanguage(prompt, req.Locale, req.Task == aihelper.TaskAsk), seed, req.History, after)
	if len(req.Images) > 0 {
		// The last message is the user's: the seed on a first turn, which
		// holds the question, or the question itself on a follow-up.
		messages[len(messages)-1].Images = req.Images
	}
	return preparedAsk{
		internal: cfg.Source == store.AIConfigSourceInferenceService,
		runner:   aihelper.NewRunner(client, askEnv{aiService: a, api: req.API, tenantID: tenantID}),
		messages: messages,
	}, nil
}

func (a *aiService) aiClient(cfg *store.AIConfig, req aihelper.AskRequest) (*aihelper.Client, error) {
	if cfg.Source == store.AIConfigSourceInferenceService {
		if a.proxy == nil || cfg.DeploymentID == nil || *cfg.DeploymentID == 0 {
			return nil, errAIDeploymentUnavailable
		}
		dep, err := a.store.GetDeploymentForTenant(*cfg.DeploymentID, req.TenantID)
		if err != nil || req.UserID == 0 {
			return nil, errAIDeploymentUnavailable
		}
		backend, ok, err := planning.ResolveAssistantBackend(a.store, dep, req.TenantID)
		if err != nil || !ok {
			return nil, errAIDeploymentUnavailable
		}
		if carriesImages(req) && !backend.ImageInput() {
			return nil, aihelper.ErrImageInputOff
		}
		caller := uxrecord.Caller{UserID: req.UserID, TenantID: req.TenantID, Source: uxrecord.SourcePlayground}
		return aihelper.NewInternalClient(dep.ServedName, a.proxy.InternalTransport(caller, dep.ID))
	}
	if cfg.Source != store.AIConfigSourceExternal && cfg.Source != "" {
		return nil, errNoAI
	}
	if carriesImages(req) && !cfg.ImageInput {
		return nil, aihelper.ErrImageInputOff
	}
	key, err := store.DecryptAIKey(a.box, cfg.APIKey)
	if err != nil {
		return nil, errNoAI
	}
	route, err := a.serviceRoute(cfg)
	if err != nil {
		return nil, errNoAI
	}
	return aihelper.NewClientRouted(aihelper.Endpoint{BaseURL: cfg.BaseURL, APIKey: key, Model: cfg.Model}, a.privateHosts, route), nil
}

// carriesImages reports whether an ask sends any image, in the question or
// in the thread it carries.
func carriesImages(req aihelper.AskRequest) bool {
	if len(req.Images) > 0 {
		return true
	}
	for _, m := range req.History {
		if len(m.Images) > 0 {
			return true
		}
	}
	return false
}

// seed picks the task's system prompt and gathers its subject's context. A
// free question about a subject is seeded like that subject's task, under the
// general prompt; a free question about nothing is the question alone.
func (a *aiService) seed(tenantID uint, task string, target aihelper.Target, question string) (system, seed string, err error) {
	switch task {
	case aihelper.TaskInstanceDiagnose:
		c, err := a.errorContext(tenantID, target.InstanceUUID)
		c.Question = question
		return aihelper.SystemErrorDiagnosis, c.Prompt(), err
	case aihelper.TaskModelFit:
		c, err := a.modelContext(tenantID, target.ModelID)
		c.Question = question
		return aihelper.SystemModelQA, c.Prompt(), err
	case aihelper.TaskDeploymentUnscheduled:
		c, err := a.deploymentContext(tenantID, target.DeploymentID)
		c.Question = question
		return aihelper.SystemSchedulingDiagnosis, c.Prompt(), err
	case aihelper.TaskNodeHealth:
		c, err := a.nodeContext(tenantID, target.NodeUUID)
		c.Question = question
		return aihelper.SystemNodeHealth, c.Prompt(), err
	}
	switch {
	case target.InstanceUUID != "":
		_, seed, err = a.seed(tenantID, aihelper.TaskInstanceDiagnose, target, question)
	case target.ModelID != 0:
		_, seed, err = a.seed(tenantID, aihelper.TaskModelFit, target, question)
	case target.DeploymentID != 0:
		_, seed, err = a.seed(tenantID, aihelper.TaskDeploymentUnscheduled, target, question)
	case target.NodeUUID != "":
		_, seed, err = a.seed(tenantID, aihelper.TaskNodeHealth, target, question)
	default:
		seed = question
	}
	return aihelper.SystemAsk, seed, err
}

// deploymentContext gathers why a deployment's replicas are not placed: what
// one replica needs, where it may go, and the scheduler's own refusal.
func (a *aiService) deploymentContext(tenantID, id uint) (aihelper.DeploymentContext, error) {
	dep, err := a.store.GetDeploymentForTenant(id, tenantID)
	if err != nil {
		return aihelper.DeploymentContext{}, err
	}
	c := aihelper.DeploymentContext{
		DeploymentID: dep.ID, Name: dep.Name, State: string(dep.State), Engine: dep.Engine, Replicas: dep.Replicas,
		GPUNeed: planning.ReplicaGPUNeed(dep), VRAMLimitBytes: dep.VRAMLimitBytes, NNodes: dep.NNodes, Strategy: string(dep.PlacementStrategy),
	}
	if m, err := a.store.GetModelForTenant(dep.ModelID, tenantID); err == nil {
		c.Model = m.Name
	}
	if reqs, err := a.store.DeploymentRequirements(dep.ID); err == nil {
		c.Requirements = reqs
	}
	insts, err := a.store.InstancesForDeployment(dep.ID)
	if err != nil {
		return aihelper.DeploymentContext{}, err
	}
	names := map[uint]string{}
	for i := range insts {
		if i == seedInstances {
			break
		}
		in := insts[i]
		if _, ok := names[in.NodeID]; !ok {
			if n, err := a.store.NodeByID(in.NodeID); err == nil {
				names[in.NodeID] = n.DisplayName()
			}
		}
		c.Instances = append(c.Instances, aihelper.InstanceLine{UUID: in.UUID, State: in.State, Node: names[in.NodeID], Message: in.Message})
	}
	if ev, found, err := a.store.LatestScheduleEvent(dep.ID); err == nil && found {
		var data any
		_ = json.Unmarshal([]byte(ev.Data), &data)
		c.Refusal = map[string]any{"code": ev.Code, "message": ev.Message, "data": data}
		c.RefusalAtMS = ev.CreatedAt.UnixMilli()
		if first, found, err := a.store.FirstScheduleEvent(dep.ID); err == nil && found {
			c.FirstRefusalMS = first.CreatedAt.UnixMilli()
		}
	}
	return c, nil
}

// nodeContext gathers granted hardware health and this tenant's workloads.
// Platform logs and foreign process identities have no tenant-safe projection.
func (a *aiService) nodeContext(tenantID uint, uuid string) (aihelper.NodeContext, error) {
	n, err := a.store.NodeWithGPUsForTenant(uuid, tenantID, store.GrantActionRead)
	if err != nil {
		return aihelper.NodeContext{}, err
	}
	c := aihelper.NodeContext{
		NodeUUID: n.UUID, Name: n.DisplayName(), State: n.ConnectionState(), Scheduling: string(n.Scheduling),
		RuntimeGPUBlocked: n.RuntimeGPUBlocked, GPUProbeError: n.GPUProbeError, LogLimit: 2 * seedNodeLogs,
		RuntimeDriver: n.RuntimeDriver, RuntimeFallbackFrom: n.RuntimeFallbackFrom, RuntimeFallbackReason: n.RuntimeFallbackReason,
	}
	if a.online != nil {
		c.State = n.ConnectionStateForSession(a.online(n.UUID))
	}
	if c.Scheduling == "" {
		c.Scheduling = "schedulable"
	}
	if n.LastSeenAt != nil {
		c.LastSeenMS = n.LastSeenAt.UnixMilli()
	}
	if hw, err := a.nodeProfileForTenant(uuid, tenantID); err == nil {
		c.Hardware = hw
	}
	// Grant-filtered card status is safe to show; foreign process identities
	// and free-form agent evidence may contain another tenant's workload.
	for _, g := range n.GPUs {
		c.GPUs = append(c.GPUs, aihelper.GPUHealthLine{
			Index: g.Index, PCIeBDF: g.PCIeBDF, Name: g.Name, Level: gpuHealthLevel(g), Code: g.HealthCode,
			Schedulable: g.CanTakeWork(), Ownership: g.Ownership,
		})
	}
	if t, topoErr := a.store.NodeTopologyForTenant(uuid, tenantID); topoErr == nil && t != nil {
		c.FastCliques = t.FastCliques
	}
	insts, err := a.store.InstancesForNodeForTenant(n.ID, tenantID, seedInstances)
	if err != nil {
		return aihelper.NodeContext{}, err
	}
	for i, in := range insts {
		if i == seedInstances {
			break
		}
		c.Instances = append(c.Instances, aihelper.InstanceLine{UUID: in.UUID, State: in.State, Message: in.Message})
	}
	return c, nil
}

// gpuHealthLevel is the card's level, lower-cased for the assistant's
// vocabulary. The level itself is normalized when the card is stored
// (accelerator.CardHealthLevel), so there is nothing to interpret here.
func gpuHealthLevel(g store.GPU) string {
	return strings.ToLower(accelerator.NormalizeHealthLevel(g.HealthStatus))
}

// serviceRoute is how calls to the service leave the server: its own proxy
// choice, with the management node's proxy read per call so a change reaches a
// running answer's next call.
func (a *aiService) serviceRoute(cfg *store.AIConfig) (func() (outbound.Route, error), error) {
	proxyURL := ""
	if cfg.ProxyMode == string(aihelper.ProxyCustom) {
		plain, err := store.DecryptAIKey(a.box, cfg.ProxyURL)
		if err != nil {
			return nil, err
		}
		proxyURL = plain
	}
	return aihelper.ProxyRoute(aihelper.ProxyMode(cfg.ProxyMode), proxyURL, func() (proto.NetworkConfig, error) {
		return planning.ControlPlaneNetwork(a.store)
	}), nil
}
