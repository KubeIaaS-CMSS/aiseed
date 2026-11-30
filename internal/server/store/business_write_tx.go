package store

import (
	"context"

	"gorm.io/gorm"
)

func (s *Store) withBusinessWriteTx(ctx context.Context, fn func(*gorm.DB) error) error {
	return s.withBusinessWritePoolTx(ctx, s.db, fn)
}

// withBusinessWritePoolTx runs a business mutation on the supplied pool and
// holds nothing past GORM's actual commit or rollback. The maintenance phase
// is not read here: nothing can move it while the process runs, and startup
// already refuses a database left off serving.
func (s *Store) withBusinessWritePoolTx(ctx context.Context, db *gorm.DB, fn func(*gorm.DB) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	return db.WithContext(ctx).Transaction(fn)
}
