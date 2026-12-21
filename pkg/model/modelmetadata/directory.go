package modelmetadata

// DirectoryFacts describes the files observed during one directory inspection.
// It is transient evidence, separate from format recognition and admission.
type DirectoryFacts struct {
	HasPayload         bool   `json:"has_payload"`
	UnfinishedDownload string `json:"unfinished_download,omitempty"`
}
