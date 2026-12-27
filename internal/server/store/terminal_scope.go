package store

import (
	"errors"
	"strings"

	"gorm.io/gorm"
)

// InstanceByContainerRefOnNode resolves a terminal ref using existing runtime
// facts. The UUID fallback keeps older clients working while the normal ref is
// the container ID reported by the agent.
func (s *Store) InstanceByContainerRefOnNode(ref string, nodeID uint) (*Instance, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" || nodeID == 0 {
		return nil, ErrNotFound
	}
	var instance Instance
	err := s.reader().Where("(container_id = ? OR uuid = ?) AND node_id = ?", ref, ref, nodeID).Order("id desc").First(&instance).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &instance, err
}
