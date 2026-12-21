package store

import (
	"aiseed.ai/aiseed/internal/proto"
	"gorm.io/gorm"
)

// instanceReadFiles reads only the files named by this generation. Missing or
// withdrawn rows must not become apparently valid instance references.
func instanceReadFiles(db *gorm.DB, reads [][]InstanceModelFile) (map[uint]ModelFile, error) {
	ids := make(map[uint]uint)
	for _, rank := range reads {
		for _, read := range rank {
			if model, exists := ids[read.ModelFileID]; exists && model != read.ModelID {
				return nil, ErrStateChanged
			}
			ids[read.ModelFileID] = read.ModelID
		}
	}
	files := make(map[uint]ModelFile, len(ids))
	if len(ids) == 0 {
		return files, nil
	}
	keys := make([]uint, 0, len(ids))
	for id := range ids {
		keys = append(keys, id)
	}
	var rows []ModelFile
	if err := db.Where("id IN ?", keys).Where(`NOT EXISTS (SELECT 1 FROM model_files withdrawn WHERE withdrawn.model_id = model_files.model_id AND withdrawn.storage_id = model_files.storage_id AND withdrawn.node_id = 0 AND withdrawn.state = ?)`, proto.MFDeleting).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) != len(ids) {
		return nil, ErrStateChanged
	}
	for _, row := range rows {
		if row.ModelID != ids[row.ID] || !row.Ready() {
			return nil, ErrStateChanged
		}
		files[row.ID] = row
	}
	return files, nil
}

func sameModelFileIdentity(a, b ModelFile) bool {
	return a.ID == b.ID && a.ModelID == b.ModelID && a.StorageID == b.StorageID && a.NodeID == b.NodeID &&
		a.Path == b.Path && a.Acquisition == b.Acquisition && a.State == b.State && a.TransferID == b.TransferID
}

func checkInstanceReadFiles(db *gorm.DB, reads [][]InstanceModelFile, expected map[uint]ModelFile) error {
	files, err := instanceReadFiles(db, reads)
	if err != nil {
		return err
	}
	for id, file := range files {
		if before, ok := expected[id]; !ok || !sameModelFileIdentity(before, file) {
			return ErrStateChanged
		}
	}
	return nil
}
