package reporting

import "aiseed.ai/aiseed/internal/server/distribution"

// Settings is the slice of server settings the daily report and the notice
// bell read. The app's settings object implements it; this package does not
// need the whole console configuration.
type Settings interface {
	UsageReport() (bool, bool)
	SetUsageReport(bool) error
	InstallID() string
	UpdateChannel() (string, bool)
	AutoCheckUpdates() (bool, bool)
}

var _ = distribution.SeverityInfo
