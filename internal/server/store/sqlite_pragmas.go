package store

import "strings"

// SQLite settings belong to a connection, not to the database file, so they
// cannot be applied once after Open and forgotten: database/sql discards a
// connection the driver reports as bad and opens a replacement with the
// defaults. For the writer that replacement comes back synchronous=FULL (a
// disk flush on every commit - exactly the stall this pool was tuned away
// from) with a 2 MB page cache, and nothing would say so.
//
// DSN parameters are applied by the driver to every connection it opens, which
// is what makes the settings hold for the life of the process. They are also
// what a second *process* opening the same file gets, so the read pool and any
// maintenance tool see the same settings.
//
// journal_mode=WAL is the one setting SQLite records in the file itself; it is
// listed here as well so a database written by an older release comes back in
// WAL the first time this build opens it.

// sqliteWriterPragmas are the settings every connection that writes must have.
var sqliteWriterPragmas = []string{
	"journal_mode(WAL)",
	// WAL + NORMAL fsyncs at checkpoints instead of at every commit. Under WAL
	// the worst case is losing the most recent commits to an OS crash, never a
	// corrupt database - and the control plane's writes are agent reports that
	// the next reconnect replays anyway. FULL made every status report wait on
	// a disk flush, which is what let progress traffic block node heartbeats.
	// The observability stores (tsdb, logstore) already run this way.
	"synchronous(NORMAL)",
	"busy_timeout(5000)",
	// A page cache per connection, in KiB when negative. The 2 MB default is
	// smaller than the nodes and instances working set a status poll or a
	// fleet rebuild reads over and over.
	"cache_size(-32000)",
	// Sorts and GROUP BYs over the timeline stay off the disk.
	"temp_store(MEMORY)",
}

// sqliteReaderPragmas are the read pool's settings. Its price is paid four
// times over (readSQLDB), so its cache is smaller per connection than the
// writer's; the two together stay under 100 MB.
var sqliteReaderPragmas = []string{
	"busy_timeout(5000)",
	"cache_size(-16000)",
	"temp_store(MEMORY)",
}

// withPragmas appends pragmas to dsn as _pragma parameters, keeping any query
// it already carries. An empty dsn (an in-memory database) is left to the
// caller: it is replaced with its file: URI before this is called.
func withPragmas(dsn string, pragmas ...string) string {
	if len(pragmas) == 0 {
		return dsn
	}
	separator := "?"
	if strings.Contains(dsn, "?") {
		separator = "&"
	}
	var b strings.Builder
	b.Grow(len(dsn) + 24*len(pragmas))
	b.WriteString(dsn)
	for _, pragma := range pragmas {
		b.WriteString(separator)
		b.WriteString("_pragma=")
		b.WriteString(pragma)
		separator = "&"
	}
	return b.String()
}
