package modelscan

import (
	"context"
	"errors"

	"aiseed.ai/aiseed/pkg/model/modelmetadata"
)

// CanRemoveDirectory checks the exact directory immediately before mutation.
// A parent that happens to contain one entry is not that entry's directory.
func CanRemoveDirectory(ctx context.Context, root, dir string) (bool, error) {
	var report modelmetadata.Report
	var err error
	if root == "" {
		report, err = ParseMetadata(ctx, dir)
	} else {
		report, err = ParseMetadataWithin(ctx, root, dir)
	}
	if err != nil {
		return false, err
	}
	if report.ReadError {
		return false, errors.New("model directory inspection could not read all metadata")
	}
	if report.ValidateSingleEntry() != nil {
		return false, nil
	}
	// Ancestor-aware recognition may use a repository-relative coordinate.
	// Confirm the selected directory itself is the entry, not a container of it.
	if root != "" {
		report, err = ParseMetadata(ctx, dir)
		if err != nil {
			return false, err
		}
		if report.ReadError {
			return false, errors.New("model directory inspection could not read all metadata")
		}
	}
	_, facts, err := InspectModelDir(ctx, dir)
	if err != nil {
		return false, err
	}
	return facts.HasPayload && facts.UnfinishedDownload == "" && report.ValidateSingleEntry() == nil && report.Entries[0].Path == ".", nil
}
