package store

import (
	"time"

	"gorm.io/gorm"
)

// The two material tables stay declared even though a standalone server has no
// reader for them. Migrations 237 and 238 already ran on deployed databases: a
// migration that stops declaring a table it once created breaks the version
// chain, so the declarations outlive the code that populated them.

// MaterialReplica is one member's durable copy of a required file digest.
type MaterialReplica struct {
	Digest string `gorm:"primaryKey;size:64"`
	// The member ID keeps its 64 bits in SQLite's signed INTEGER range.
	MemberID   int64  `gorm:"primaryKey"`
	Path       string `gorm:"size:512;not null"`
	RecordedAt time.Time
}

// MaterialRemoteReceipt records a peer's acknowledgement for a
// content-addressed file.
type MaterialRemoteReceipt struct {
	Digest string `gorm:"primaryKey;size:64"`
	// The member ID keeps its 64 bits in SQLite's signed INTEGER range.
	MemberID   int64 `gorm:"primaryKey"`
	Bytes      int64 `gorm:"not null"`
	RecordedAt time.Time
}

func migrateMaterialReplicas(db *gorm.DB) error {
	return db.AutoMigrate(&MaterialReplica{})
}

func migrateMaterialRemoteReceipts(db *gorm.DB) error {
	return db.AutoMigrate(&MaterialRemoteReceipt{})
}
