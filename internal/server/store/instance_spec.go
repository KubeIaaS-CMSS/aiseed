package store

import (
	"encoding/json"
	"fmt"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/dockerlimits"
)

// DesiredState decodes the desired state the instance was launched with and
// orders have since rewritten (the spec column).
func (in *Instance) DesiredState() (proto.InstanceDesiredState, error) {
	var spec proto.InstanceDesiredState
	if in.DesiredStateJSON == "" {
		return spec, fmt.Errorf("instance %s has no desired state", in.UUID)
	}
	if err := json.Unmarshal([]byte(in.DesiredStateJSON), &spec); err != nil {
		return spec, fmt.Errorf("decode instance %s desired state: %w", in.UUID, err)
	}
	return spec, nil
}

// SleepIntent is the sleep level the instance's desired state orders; 0
// (awake) when it has none or cannot be read. It decodes only that field,
// since the gateway asks per request.
func (in *Instance) SleepIntent() int {
	if in == nil || in.DesiredStateJSON == "" {
		return 0
	}
	var spec struct {
		DesiredSleep int `json:"desired_sleep"`
	}
	if json.Unmarshal([]byte(in.DesiredStateJSON), &spec) != nil {
		return 0
	}
	return spec.DesiredSleep
}

// rewriteDesiredState applies change to an instance's desired state inside a
// transaction and stores it when change reports it changed something.
func rewriteDesiredState(tx *gorm.DB, in *Instance, change func(*proto.InstanceDesiredState) bool) error {
	spec, err := in.DesiredState()
	if err != nil {
		return err
	}
	if !change(&spec) {
		return nil
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	if err := tx.Model(&Instance{}).Where("id = ?", in.ID).Update("spec", string(raw)).Error; err != nil {
		return err
	}
	in.DesiredStateJSON = string(raw)
	return nil
}

// MemoryLimit is the container memory limit the instance was launched with
// (ADR 0095), from its launch snapshot; 0 when it had none or the spec
// cannot be read. Legacy raw limits retain configured provenance.
func (in *Instance) MemoryLimit() int64 {
	if resources := in.ContainerResourceLimits(); resources != nil {
		return resources.MemoryBytes
	}
	return 0
}

// ContainerResourceLimits reads the immutable launch, preserving legacy raw
// limits as recorded configuration. Known non-CLI runtimes never applied those
// options; unknown legacy runtimes are conservatively bounded for L1 safety.
// DesiredState itself stays unchanged, so benchmark snapshots still distinguish
// a configured raw limit from observed/typed runtime enforcement.
func (in *Instance) ContainerResourceLimits() *proto.ContainerResources {
	if in == nil {
		return nil
	}
	var desired struct {
		Launch struct {
			Resources  *proto.ContainerResources `json:"resources"`
			DockerArgs []string                  `json:"docker_args"`
		} `json:"launch"`
	}
	if json.Unmarshal([]byte(in.DesiredStateJSON), &desired) != nil {
		return nil
	}
	if desired.Launch.Resources != nil {
		return desired.Launch.Resources
	}
	var observation struct {
		Runtime string `json:"runtime"`
	}
	_ = json.Unmarshal([]byte(in.RuntimeObservation), &observation)
	switch observation.Runtime {
	case proto.RuntimeDriverHost, proto.RuntimeDriverUdocker, "runveil", proto.RuntimeDriverKube:
		return nil
	}
	limits := dockerlimits.LegacyLimits(desired.Launch.DockerArgs)
	if limits.CPUMillis <= 0 && limits.MemoryBytes <= 0 {
		return nil
	}
	resources := &proto.ContainerResources{CPUMillis: max(limits.CPUMillis, 0), MemoryBytes: max(limits.MemoryBytes, 0), CPUSource: proto.ContainerResourceSourceNone, MemorySource: proto.ContainerResourceSourceNone}
	if resources.CPUMillis > 0 {
		resources.CPUSource = proto.ContainerResourceSourceLegacyDockerArgs
	}
	if resources.MemoryBytes > 0 {
		resources.MemorySource = proto.ContainerResourceSourceLegacyDockerArgs
	}
	return resources
}

func launchMemoryLimit(spec string) int64 { return (&Instance{DesiredStateJSON: spec}).MemoryLimit() }

// InstanceMemoryLimits reads the container memory limit each of uuids was
// launched with, from the spec of just those rows. An instance launched
// without one, or no longer on record, is absent.
func (s *Store) InstanceMemoryLimits(uuids []string) (map[string]int64, error) {
	return instanceMemoryLimits(s.reader(), uuids)
}

func (s *Store) InstanceMemoryLimitsForTenant(uuids []string, tenantID uint) (map[string]int64, error) {
	if tenantID == 0 {
		return nil, ErrTenantContextRequired
	}
	return instanceMemoryLimits(s.reader().Where("deployment_id IN (SELECT id FROM deployments WHERE tenant_id = ?)", tenantID), uuids)
}

func instanceMemoryLimits(db *gorm.DB, uuids []string) (map[string]int64, error) {
	out := map[string]int64{}
	if len(uuids) == 0 {
		return out, nil
	}
	var rows []struct {
		UUID               string
		Spec               string
		RuntimeObservation string
	}
	if err := db.Model(&Instance{}).Select("uuid, spec, runtime_observation").Where("uuid IN ?", uuids).Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		if limit := (&Instance{DesiredStateJSON: row.Spec, RuntimeObservation: row.RuntimeObservation}).MemoryLimit(); limit > 0 {
			out[row.UUID] = limit
		}
	}
	return out, nil
}

// Asleep reports whether a sleep order or an observed sleep level excludes requests.
func (in *Instance) Asleep() bool { return in != nil && (in.SleepLevel > 0 || in.SleepIntent() > 0) }
