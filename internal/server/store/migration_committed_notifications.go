package store

import "gorm.io/gorm"

// The outbox table is retained in the migration history so a fresh database
// replays the same schema path as an upgraded one; migration 251 drops it at
// the end. These functions have no other caller.
type committedNotification struct {
	RequestKey string `gorm:"primaryKey;size:128"`
	ResourceID string `gorm:"size:64;not null;uniqueIndex:idx_notify_topic_resource,priority:2"`
	Topic      string `gorm:"size:32;not null;uniqueIndex:idx_notify_topic_resource,priority:1"`
	Reason     string `gorm:"size:32;not null"`
	Published  bool
	Revision   uint64 `gorm:"not null;default:0"`
}

func migrateCommittedNotifications(db *gorm.DB) error {
	return db.AutoMigrate(&committedNotification{})
}

// migrateNotificationTopicResource lets two topics use the same bus key.
func migrateNotificationTopicResource(db *gorm.DB) error {
	if err := db.Exec("DROP INDEX IF EXISTS idx_committed_notifications_resource_id").Error; err != nil {
		return err
	}
	return db.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_notify_topic_resource ON committed_notifications(topic, resource_id)").Error
}

func migrateNotificationRevision(db *gorm.DB) error {
	if db.Migrator().HasColumn(&committedNotification{}, "revision") {
		return nil
	}
	return db.Exec("ALTER TABLE committed_notifications ADD COLUMN revision INTEGER NOT NULL DEFAULT 0").Error
}
