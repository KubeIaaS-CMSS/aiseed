package deployment

import (
	"encoding/json"
	"strings"

	"aiseed.ai/aiseed/internal/server/inferenceapi"
	"aiseed.ai/aiseed/internal/server/store"
)

// initTemplateModelInferenceConfig builds the transient model contract a
// template create validates. Empty operations ([] included) and the legacy
// bare-chat placeholder take the template declaration; an explicit non-empty
// contract stays. The returned declaration is persisted only by the final
// deployment transaction, so a refused health check or resource plan cannot
// change the model or emit an inference-config event.
func (s *Service) initTemplateModelInferenceConfig(selection *templateSelection, model *store.Model) (*store.Model, templateInferenceConfig, error) {
	config := templateInferenceConfig{}
	if selection == nil || selection.Model == nil || model == nil {
		return model, config, nil
	}
	operations := ""
	var contract inferenceapi.Contract
	if len(selection.APIContract) > 0 && json.Unmarshal(selection.APIContract, &contract) == nil && len(contract.Operations) > 0 {
		encoded, err := json.Marshal(contract.Operations)
		if err != nil {
			return nil, config, err
		}
		operations = string(encoded)
	}
	modalities := strings.TrimSpace(selection.Model.InputModalities)
	if operations == "" && modalities == "" {
		return model, config, nil
	}
	config = templateInferenceConfig{modelID: model.ID, operations: operations, inputModalities: modalities}
	candidate := *model
	if operations != "" && (store.OperationsUnset(model.Operations) || store.IsDefaultTemplateOperations(model.Operations)) {
		candidate.Operations = operations
	}
	if modalities != "" && strings.TrimSpace(model.InputModalities) == "" {
		candidate.InputModalities = modalities
	}
	return &candidate, config, nil
}

// applyCurrentModelAPIContract makes the model row's editable operations the
// effective contract for this deployment request. Template specs still supply
// the initial contract when the resolved model predates model-level inference
// configuration, has empty operations ([] included), or holds a legacy bare
// chat or inferred video placeholder while the spec declares operations of its
// own. A spec without operations has nothing to supply, so the placeholder's
// normalized contract stays.
func applyCurrentModelAPIContract(selection *templateSelection, model *store.Model) {
	if selection == nil || model == nil || store.OperationsUnset(model.Operations) {
		return
	}
	if selection.Spec != nil && store.IsDefaultTemplateOperations(model.Operations) && declaresOperations(selection.APIContract) {
		return
	}
	contract := inferenceapi.ModelContract(model)
	var templateContract inferenceapi.Contract
	if json.Unmarshal(selection.APIContract, &templateContract) == nil {
		contract.TokenizerRef = templateContract.TokenizerRef
		// The template's metrics port is a launch fact (the instance reserves
		// it and the launch states it), so it stays in the snapshot. The rest
		// of api.metrics is read from the tier's current declaration.
		if templateContract.Metrics != nil && templateContract.Metrics.Port != "" {
			contract.Metrics = &inferenceapi.Metrics{Port: templateContract.Metrics.Port}
		}
		// Routes and the health probe are the service's, which the model
		// row does not describe: they stay as the template declares (ADR 0100).
		contract.Routes = templateContract.Routes
		contract.HealthEndpoint = templateContract.HealthEndpoint
		contract.HealthProbe = templateContract.HealthProbe
	}
	encoded, err := json.Marshal(contract)
	if err == nil {
		selection.APIContract = encoded
	}
}

func declaresOperations(raw json.RawMessage) bool {
	var contract inferenceapi.Contract
	return len(raw) > 0 && json.Unmarshal(raw, &contract) == nil && len(contract.Operations) > 0
}

func EffectiveTemplateAPIContract(model store.InferenceModel, spec store.InferenceSpecRow) (json.RawMessage, error) {
	_ = model
	var explicit *inferenceapi.Contract
	if raw := strings.TrimSpace(spec.APIContract); raw != "" && raw != "null" {
		var contract inferenceapi.Contract
		if err := json.Unmarshal([]byte(raw), &contract); err != nil {
			return nil, err
		}
		explicit = &contract
	}
	// A spec with no declared operations intentionally
	// has no Playground/API operation until the user edits the model config.
	contract := inferenceapi.Contract{HealthEndpoint: "/health", Operations: []inferenceapi.Operation{}}
	if explicit != nil {
		var err error
		contract, err = inferenceapi.NormalizeContract(*explicit)
		if err != nil {
			return nil, err
		}
	}
	encoded, err := json.Marshal(contract)
	return json.RawMessage(encoded), err
}
