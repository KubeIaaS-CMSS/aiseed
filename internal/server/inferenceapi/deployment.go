package inferenceapi

import (
	"encoding/json"
	"strings"
)

// ModelOperations exposes only the model's current operation declaration.
// The entity remains owned by its persistence layer.
type ModelOperations interface{ InferenceOperations() string }

// DeploymentModel identifies the configured model of a deployment.
type DeploymentModel interface{ InferenceModelID() uint }

// OperationsReader reads one editable operation declaration by primary key.
type OperationsReader interface{ ModelOperations(uint) (string, error) }

// ResolveDeploymentContract resolves the operation contract from the model's
// current editable configuration, so operation changes take effect
// immediately for proxy, Playground, and deployment views. It reads only the
// deployment's model: the Playground calls it once per request, which must
// not read the deployment's instances.
func ResolveDeploymentContract(st OperationsReader, deployment DeploymentModel) Contract {
	if st == nil || deployment == nil || deployment.InferenceModelID() == 0 {
		return emptyModelContract()
	}
	operations, err := st.ModelOperations(deployment.InferenceModelID())
	if err != nil {
		return emptyModelContract()
	}
	return modelContract(operations)
}

// ModelContract parses and normalizes a model's current editable operations.
// Empty or malformed persisted values deliberately produce no operations;
// callers must not silently infer Chat from legacy capability metadata.
func ModelContract(model ModelOperations) Contract {
	if model == nil {
		return emptyModelContract()
	}
	return modelContract(model.InferenceOperations())
}

func modelContract(operationsJSON string) Contract {
	if strings.TrimSpace(operationsJSON) == "" {
		return emptyModelContract()
	}
	var operations []Operation
	if json.Unmarshal([]byte(operationsJSON), &operations) != nil {
		return emptyModelContract()
	}
	if len(operations) == 0 {
		return emptyModelContract()
	}
	contract, err := NormalizeContract(Contract{Operations: operations})
	if err != nil {
		return emptyModelContract()
	}
	return contract
}

func emptyModelContract() Contract {
	return Contract{HealthEndpoint: "/health", Operations: []Operation{}}
}

// contractFromJSON decodes and validates a persisted API contract. It remains
// a small compatibility helper for callers and tests that read legacy JSON
// snapshots; model-level deployment resolution itself uses ModelContract.
func contractFromJSON(raw json.RawMessage) (Contract, bool) {
	raw = json.RawMessage(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return Contract{}, false
	}
	var contract Contract
	if err := json.Unmarshal(raw, &contract); err != nil {
		return Contract{}, false
	}
	normalized, err := NormalizeContract(contract)
	if err != nil {
		return Contract{}, false
	}
	return normalized, true
}

// DeploymentRoutes are the declared routes (routes.go) of the API contract a
// deployment was created with, in its catalog selection snapshot: routes are
// serving behaviour, so a template edit reaches a deployment when it is
// updated, not before. A snapshot that names no routes is not decoded, and
// one that cannot be read has none.
type DeploymentSnapshot interface{ InferenceSelectionSnapshot() string }

func DeploymentRoutes(deployment DeploymentSnapshot) []Route {
	if deployment == nil || !strings.Contains(deployment.InferenceSelectionSnapshot(), `"routes"`) {
		return nil
	}
	var selection struct {
		API *Contract `json:"api"`
	}
	if json.Unmarshal([]byte(deployment.InferenceSelectionSnapshot()), &selection) != nil || selection.API == nil {
		return nil
	}
	routes, err := NormalizeRoutes(selection.API.Routes)
	if err != nil {
		return nil
	}
	return routes
}
