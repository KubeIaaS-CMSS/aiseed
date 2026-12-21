package proto

// RPCStorageDirectoryRemove is separate from legacy removal: an old agent
// must reject it rather than ignore the operation identity or directory guard.
const RPCStorageDirectoryRemove = "storage.directory.remove"

// DirectoryRemoveParams names one persisted deletion intent. Path binds the
// absolute inspected directory; shared requests also name StorageID and RelPath
// and require that the agent's current root resolves to exactly that Path.
type DirectoryRemoveParams struct {
	StorageID  uint   `json:"storage_id,omitempty"`
	RelPath    string `json:"rel_path,omitempty"`
	Path       string `json:"path,omitempty"`
	DeletionID string `json:"deletion_id"`
}

// DirectoryRemoveResult acknowledges the exact intent and one durable outcome.
// Both removed and retained are final: repeating the ID never removes a later
// directory or re-inspects one that this intent already chose to retain.
type DirectoryRemoveResult struct {
	StorageID     uint   `json:"storage_id,omitempty"`
	RelPath       string `json:"rel_path,omitempty"`
	Path          string `json:"path"`
	DeletionID    string `json:"deletion_id"`
	Removed       bool   `json:"removed"`
	FilesRetained bool   `json:"files_retained"`
}
