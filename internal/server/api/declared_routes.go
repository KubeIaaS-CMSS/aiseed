package api

import (
	"aiseed.ai/aiseed/internal/server/api/dto"
	"aiseed.ai/aiseed/internal/server/inferenceapi"
)

func declaredRoutesView(routes []inferenceapi.Route, servedName string) []dto.DeclaredRoute {
	normalized, err := inferenceapi.NormalizeRoutes(routes)
	if err != nil || len(normalized) == 0 {
		return nil
	}
	out := make([]dto.DeclaredRoute, 0, len(normalized))
	for _, route := range normalized {
		view := dto.DeclaredRoute{Name: route.Name, Path: route.Path, Upstream: route.Upstream, Methods: route.Methods}
		if example, err := inferenceapi.BuildRouteExample(route, servedName, nil); err == nil {
			view.Example = &example
		}
		out = append(out, view)
	}
	return out
}
