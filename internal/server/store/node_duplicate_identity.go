package store

import (
	"strings"
	"time"
)

// SetNodeDuplicateIdentity records that another host is presenting this node's
// identity, and when it last took the session. Two agents sharing one identity
// replace each other's connection, so the node's hostname keeps changing and
// every stream through it is cut; the hub sees both hosts, and the node list can
// then say why the node flaps instead of showing a name that keeps changing.
func (s *Store) SetNodeDuplicateIdentity(uuid, host string, at time.Time) error {
	res := s.db.Model(&Node{}).Where("uuid = ?", uuid).Updates(map[string]any{
		"duplicate_host": strings.TrimSpace(host), "duplicate_seen_at": at.UTC(),
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	s.publishNode(uuid, "duplicate_identity")
	return nil
}
