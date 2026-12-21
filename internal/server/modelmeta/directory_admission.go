package modelmeta

import (
	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/pkg/model/modelmetadata"
)

// AdmitDirectory returns recognition warnings only after an explicit force request.
// Older agents may still register a recognized directory, but cannot establish
// the physical evidence required to force registration or delete its files.
func AdmitDirectory(report *modelmetadata.Report, facts *modelmetadata.DirectoryFacts, force bool) (*messages.ProductError, error) {
	if report == nil || (force && facts == nil) {
		return nil, messages.NewProductError(messages.ErrorAgentUpgradeRequired, "upgrade the agent to validate model directory metadata before registration", nil)
	}
	if report.ReadError {
		return nil, directoryReadError()
	}
	if facts != nil {
		if facts.UnfinishedDownload != "" {
			return nil, messages.NewProductError(messages.ErrorModelDirectoryUnfinished, "model directory has an unfinished download: "+facts.UnfinishedDownload, map[string]any{"path": facts.UnfinishedDownload})
		}
		if !facts.HasPayload {
			return nil, messages.NewProductError(messages.ErrorModelDirectoryEmpty, "model directory holds no files", nil)
		}
	}
	if err := report.ValidateSingleEntry(); err != nil {
		params := map[string]any{"entry_count": len(report.Entries), "force_allowed": facts != nil}
		if len(report.Entries) == 1 {
			params["missing_files"] = report.Entries[0].Missing
		}
		warning := messages.NewProductError(messages.ErrorModelDirectoryRecognition, err.Error(), params)
		if force {
			return warning, nil
		}
		return nil, warning
	}
	return nil, nil
}

// DeleteDirectoryFiles refuses unknown evidence; a known changed or incomplete directory
// permits removing its registration while retaining all files.
func DeleteDirectoryFiles(report *modelmetadata.Report, facts *modelmetadata.DirectoryFacts) (bool, error) {
	if report == nil || facts == nil {
		return false, messages.NewProductError(messages.ErrorAgentUpgradeRequired, "upgrade the agent to check the model directory before deleting files", nil)
	}
	if report.ReadError {
		return false, directoryReadError()
	}
	_, err := AdmitDirectory(report, facts, false)
	return err == nil, nil
}

func directoryReadError() error {
	return messages.NewProductError(messages.ErrorModelDirectoryUnreadable, "model directory inspection could not read all metadata; restore access and check again", map[string]any{"force_allowed": false})
}
