package api

import (
	"context"
	"errors"
	"net/http"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/internal/server/modelmeta"
	"aiseed.ai/aiseed/internal/server/store"
)

func registeredDirectory(file *store.ModelFile) bool {
	return file.Acquisition == proto.ModelAcquireRegistered || file.Acquisition == proto.ModelAcquireImported
}

// Reserve every node that can read the directory using the barrier already
// held by controller launches until their model-file references are committed.
// It is a nonblocking reservation; no lock is held across inspection or RPC.
func (a *apiHandlers) reserveDirectoryDeletion(file *store.ModelFile, storage *store.Storage) (func(), error) {
	ids := []uint{file.NodeID}
	if file.NodeID == 0 {
		nodes, err := a.d.Store.NodesForStorage(storage)
		if err != nil {
			return nil, err
		}
		ids = make([]uint, len(nodes))
		for i := range nodes {
			ids[i] = nodes[i].ID
		}
	}
	release, ok := a.d.Store.TryEvictNodeCaches(ids)
	if !ok {
		return nil, store.ErrStateChanged
	}
	return release, nil
}

// Inspection does not withdraw a directory. Reserve its resource after that
// read and before the final eligibility check, remote mutation and commit.
func (a *apiHandlers) reserveInspectedDirectory(file *store.ModelFile) (func(), error) {
	release, ok := a.d.Store.TryEvictModelFile(store.FileRef{ModelID: file.ModelID, StorageID: file.StorageID, NodeID: file.NodeID})
	if !ok {
		return nil, store.ErrStateChanged
	}
	return release, nil
}

func writeModelDirectoryForgetError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrReferenced):
		writeModelFileReferenced(w, err)
	case errors.Is(err, store.ErrStateChanged):
		writeProductError(w, http.StatusConflict, messages.ErrorModelDirectoryChanged, "model directory registration changed during inspection; reload and check again", nil)
	default:
		writeStoreErr(w, err)
	}
}

func (a *apiHandlers) mayDeleteDirectory(ctx context.Context, nodeUUID, path string, storageID uint) (bool, error) {
	if a.d.CallNode == nil {
		return false, messages.NewProductError(ErrorNodeRPCUnavailable, "node RPC is not configured", nil)
	}
	inspection, err := callNodeParseModelMetadata(ctx, a.d.CallNode, nodeUUID, path, storageID)
	if err != nil {
		return false, err
	}
	return modelmeta.DeleteDirectoryFiles(inspection.Metadata, inspection.Directory)
}

// resumeDirectoryDeletion is used before fresh inspection: an unresolved RPC
// must reuse its old operation, even if the original directory has disappeared.
func (a *apiHandlers) resumeDirectoryDeletion(w http.ResponseWriter, r *http.Request, file *store.ModelFile) {
	release, err := a.reserveInspectedDirectory(file)
	if err != nil {
		writeModelDirectoryForgetError(w, err)
		return
	}
	defer release()
	a.finishDirectoryDeletion(w, r, file, store.DirectoryDeletionTarget{})
}

func (a *apiHandlers) finishDirectoryDeletion(w http.ResponseWriter, r *http.Request, file *store.ModelFile, target store.DirectoryDeletionTarget) {
	row := file
	var err error
	if row.State != proto.MFDeleting {
		row, err = a.d.Store.BeginDirectoryDeletion(*row, target)
	}
	if err != nil {
		writeModelDirectoryForgetError(w, err)
		return
	}
	operation, err := a.d.Store.DirectoryRemoval(*row)
	if err != nil {
		writeModelDirectoryForgetError(w, err)
		return
	}
	retained, err := operation.Run(r.Context(), a.d.CallNode)
	if err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	if row.NodeID == 0 {
		size := row.SizeBytes
		if retained {
			size = 0
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": row.Path, "size_bytes": size, "files_retained": retained})
		return
	}
	result := store.ModelFileEviction{LogicalBytes: row.SizeBytes, PhysicalBytes: row.Downloaded}
	if retained {
		result.PhysicalBytes = 0
	}
	writeJSON(w, http.StatusOK, struct {
		store.ModelFileEviction
		FilesRetained bool `json:"files_retained,omitempty"`
	}{result, retained})
}
