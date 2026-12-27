package planning

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/inferenceapi"
	"aiseed.ai/aiseed/internal/server/store"
)

type AssistantBackendReader interface {
	GetModelForTenant(id, tenantID uint) (*store.Model, error)
	InstancesForDeployment(id uint) ([]store.Instance, error)
}

type AssistantBackend struct {
	Sleeping        bool
	InputModalities []string
}

func (b AssistantBackend) ImageInput() bool {
	return slices.Contains(b.InputModalities, "image") || slices.Contains(b.InputModalities, "image_url")
}

// ResolveAssistantBackend applies the same current model and replica contract
// to the picker, configuration writes and actual chat requests.
func ResolveAssistantBackend(st AssistantBackendReader, dep *store.Deployment, tenantID uint) (AssistantBackend, bool, error) {
	var out AssistantBackend
	if tenantID == 0 || dep == nil || dep.TenantID != tenantID || dep.State != store.DeployActive || strings.TrimSpace(dep.ServedName) == "" {
		return out, false, nil
	}
	model, err := st.GetModelForTenant(dep.ModelID, tenantID)
	if errors.Is(err, store.ErrNotFound) {
		return out, false, nil
	}
	if err != nil {
		return out, false, err
	}
	if !slices.ContainsFunc(inferenceapi.ModelContract(model).Operations, func(op inferenceapi.Operation) bool { return op.Type == inferenceapi.OperationChat }) {
		return out, false, nil
	}
	instances, err := st.InstancesForDeployment(dep.ID)
	if err != nil {
		return out, false, err
	}
	awake, sleeping := false, false
	for i := range instances {
		in := &instances[i]
		if in.State != proto.InstRunning || in.Headless || in.APIPort <= 0 {
			continue
		}
		if InstanceAsleep(in) {
			sleeping = true
		} else {
			awake = true
			break
		}
	}
	if !awake && (!sleeping || !RequestWakes(dep, instances)) {
		return out, false, nil
	}
	out.Sleeping = !awake
	if json.Unmarshal([]byte(model.InputModalities), &out.InputModalities) != nil || out.InputModalities == nil {
		out.InputModalities = []string{}
	}
	return out, true, nil
}
