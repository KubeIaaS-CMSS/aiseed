package app

import (
	"context"

	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/deploy"
	"aiseed.ai/aiseed/internal/server/inferenceapi"
	"aiseed.ai/aiseed/internal/server/inferencecatalog"
	"aiseed.ai/aiseed/internal/server/store"
	"aiseed.ai/aiseed/internal/server/templatecatalog"
	"aiseed.ai/aiseed/internal/server/templateexport"
)

// Template export lives in templatecatalog; app keeps only the wiring name
// the assembly and its tests use.
type catalogTemplates struct {
	store *store.Store
	probe templateexport.Prober
}

func (c catalogTemplates) Export(ctx context.Context, tenantID, id uint, includeEnv []string) (dto.CatalogTemplateExport, error) {
	return templatecatalog.Exporter{Store: c.store, Probe: c.probe}.Export(ctx, tenantID, id, includeEnv)
}

// templateSource keeps the field names the app tests read; the package's own
// Source is the same shape with exported fields.
type templateSource struct {
	input    templateexport.Input
	contract inferenceapi.Contract
	instance store.Instance
}

func loadTemplateSource(st *store.Store, tenantID, id uint, includeEnv []string) (templateSource, error) {
	s, err := templatecatalog.LoadSource(st, tenantID, id, includeEnv)
	return templateSource{input: s.Input, contract: s.Contract, instance: s.Instance}, err
}

func templateSpecFromSnapshot(selection deploy.CatalogSelection, image string) (inferencecatalog.InferenceSpec, error) {
	return templatecatalog.SpecFromSnapshot(selection, image)
}
