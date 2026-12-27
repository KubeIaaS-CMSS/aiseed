package store

import (
	"encoding/json"
	"strings"

	"aiseed.ai/aiseed/internal/proto"
)

// ---- desired-state derivation (per node) ----

// DesiredStateForNode builds the full desired state pushed to a node's agent.
// Derived from instances (spec JSON) and model files — no separate desired-state
// table to drift.
func (s *Store) DesiredStateForNode(nodeID uint) (proto.DesiredState, error) {
	var ds proto.DesiredState
	ds.Storages = []proto.StorageTask{}
	if node, err := s.NodeByID(nodeID); err == nil {
		ds.ModelsRoot = s.LegacyModelsRoot(node)
		ds.RuntimePreference = node.RuntimePreference
		ds.AcceleratorPreference = node.AcceleratorPreference
		storages, err := s.StorageTasksForNode(node)
		if err != nil {
			return ds, err
		}
		ds.Storages = storages
	}
	insts, err := s.InstancesForNode(nodeID)
	if err != nil {
		return ds, err
	}
	for _, in := range insts {
		if in.State == proto.InstRemoving {
			// A failed or partially created instance may have no serialized launch
			// spec. The UUID alone is enough for the agent to remove its container.
			spec := proto.InstanceDesiredState{UUID: in.UUID, DesiredState: "stopped"}
			if in.DesiredStateJSON != "" {
				_ = json.Unmarshal([]byte(in.DesiredStateJSON), &spec)
				spec.UUID = in.UUID
				spec.DesiredState = "stopped"
			}
			ds.Instances = append(ds.Instances, spec)
			continue
		}
		if in.DesiredStateJSON == "" {
			continue
		}
		// Failed/stopped instances are not desired: excluding them prevents an
		// agent reconnect from reviving crashed containers (the controller owns
		// retry decisions, not the desired-state replay).
		if in.State == proto.InstFailed || in.State == proto.InstStopped || in.State == proto.InstPendingRemoval {
			continue
		}
		var spec proto.InstanceDesiredState
		if err := json.Unmarshal([]byte(in.DesiredStateJSON), &spec); err != nil {
			continue
		}
		// Where the node pulls the image from is planned by the hub from the
		// pull source rules as they are when the state is sent
		// (hub.planReplayImages); the instance records only what names the
		// image.
		ds.Instances = append(ds.Instances, spec)
	}
	tasks, err := s.ModelFileTasksForNode(nodeID)
	if err != nil {
		return ds, err
	}
	ds.ModelFiles = tasks
	var runs []BenchmarkRun
	nodeUUID := ""
	if n, e := s.NodeByID(nodeID); e == nil {
		nodeUUID = n.UUID
	}
	if nodeUUID != "" {
		_ = s.db.Where("load_origin = ? AND state IN ?", nodeUUID, []string{"pending", "running"}).Find(&runs).Error
		for _, run := range runs {
			apiKey, _ := DecryptAIKey(s.secretbox, run.APIKey)
			ds.Benchmarks = append(ds.Benchmarks, proto.BenchmarkSpec{ID: run.ID, DesiredState: "running", TargetURL: run.BaseURL, APIKey: apiKey, Model: run.Model, Mode: run.Mode, Dataset: json.RawMessage(run.Dataset), Search: json.RawMessage(run.Search), TokenizerRef: run.TokenizerRef, KeepDetail: run.KeepDetail, DetailCapMB: run.DetailCapMB})
		}
	}
	// The node's proxy is planned by the hub from the pull settings as they
	// are when the state is sent (planning.ProxyFor).
	auths, err := s.SourceAuths()
	if err != nil {
		return ds, err
	}
	ds.RegistryAuth = auths
	// A missing or malformed row keeps the sweep disabled; only an explicit
	// true opts the node's agents into removing foreign aiseed-named
	// containers.
	_ = json.Unmarshal([]byte(strings.TrimSpace(s.GetSetting(SettingOrphanCleanup))), &ds.OrphanCleanup)
	if images, err := s.ListEnabledImages(); err == nil {
		for _, image := range images {
			ds.ImageRefs = append(ds.ImageRefs, image.ImageRef)
		}
	}
	return ds, nil
}

// ---- helpers ----

func jsonStr(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func uintKey(id uint) string {
	b, _ := json.Marshal(id)
	return string(b)
}
