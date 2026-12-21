package store

import (
	"errors"
	sqlitedriver "github.com/glebarez/go-sqlite"
)

// writerBusy recognizes SQLite's typed SQLITE_BUSY result, including extended
// busy results. Retrying the complete rolled-back transaction re-reads admission.
func (s *Store) writerBusy(err error) bool {
	var coded *sqlitedriver.Error
	return errors.As(err, &coded) && coded.Code()&0xff == 5
}
