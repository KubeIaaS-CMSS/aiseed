package cli

import (
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"aiseed.ai/aiseed/internal/server/expose"
	"aiseed.ai/aiseed/internal/server/logstore"
	"aiseed.ai/aiseed/internal/server/logsvl"
)

// migrateLogs is the one-time `aiseed migrate-logs` command (ADR 0086):
// it reads every row of the embedded logs.db and inserts it into
// VictoriaLogs through the same jsonline mapping the running store uses,
// then prints what to put in server.yaml. The source is never modified —
// an operator inspects the result and archives the file by hand; the
// command being idempotent on rows (VL keeps both copies, the search still
// answers) makes a re-run after a partial failure safe.
//
// The command exists because ADR 0086 gives logs exactly one store: there
// is no shadow form whose live diff would catch a bad migration, so the
// migration is done once, verified by reading back, and the deployment
// then flips server.yaml.
func (o Options) migrateLogs(log *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("migrate-logs", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var dataDir, dbPath, url, from string
	fs.StringVar(&dataDir, "data", "", "data directory (default: data_dir of server.yaml next to the binary, then of the default installation, then ./data)")
	fs.StringVar(&dbPath, "logs-db", "", "source logs.db path (default <data>/logs.db)")
	fs.StringVar(&url, "url", "", "VictoriaLogs endpoint (default logs_victorialogs_url of server.yaml)")
	fs.StringVar(&from, "from", "", "migrate only rows at or after this time (RFC 3339); empty migrates everything")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if dataDir == "" {
		dataDir, _ = expose.ResolveDataDir(dataDir)
	}
	if dbPath == "" {
		dbPath = filepath.Join(dataDir, "logs.db")
	}
	if url == "" {
		var headers map[string]string
		url, headers = logsVictoriaLogsFromDataDir(dataDir)
		_ = headers
	}
	if url == "" {
		return fmt.Errorf("no VictoriaLogs endpoint: pass --url or set logs_victorialogs_url in server.yaml")
	}
	if _, err := os.Stat(dbPath); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("source logs.db does not exist: %s", dbPath)
		}
		return err
	}

	// The reader the running store uses, with the same private-host rules
	// a configured deployment has (the endpoint usually sits on the same
	// host or network as the server).
	reader := logsvl.New(logsvl.Options{
		Timeout:          30 * time.Second,
		ReadPrivateHosts: func() []string { return []string{"127.0.0.1", "localhost", "0.0.0.0"} },
	})
	defer reader.Close()
	if err := reader.Configure(url, nil); err != nil {
		return fmt.Errorf("--url: %w", err)
	}

	src, err := logstore.OpenSQLite(dbPath)
	if err != nil {
		return fmt.Errorf("open %s: %w", dbPath, err)
	}
	defer src.Close()

	var fromMS int64
	if from != "" {
		t, err := time.Parse(time.RFC3339, from)
		if err != nil {
			return fmt.Errorf("--from: %w", err)
		}
		fromMS = t.UnixMilli()
	}

	// Walk the source oldest-first in pages; the store's keyset cursor
	// paginates over the whole corpus. Search is newest-first with a
	// strictly-older cursor, so start from the newest row and walk back,
	// buffering a batch of pages before each insert.
	total := 0
	batch := make([]logstore.Entry, 0, 1000)
	var cursorTS, cursorID int64 = 0, 0
	first := true
	for {
		res, err := src.Search(logstore.Filter{FromMS: fromMS, CursorTS: cursorTS, CursorID: cursorID, Limit: 1000})
		if err != nil {
			return fmt.Errorf("read source page: %w", err)
		}
		if len(res.Entries) == 0 {
			break
		}
		if first {
			log.Info("migrating logs", "from_db", dbPath, "to", url)
			first = false
		}
		batch = append(batch, res.Entries...)
		last := res.Entries[len(res.Entries)-1]
		cursorTS, cursorID = last.TimeMS, last.ID
		if len(batch) >= 1000 {
			if err := reader.Append(batch); err != nil {
				return fmt.Errorf("insert batch (%d rows) into VictoriaLogs: %w", len(batch), err)
			}
			total += len(batch)
			batch = batch[:0]
			log.Info("migrated", "rows", total)
		}
		if len(res.Entries) < 1000 {
			break
		}
	}
	if len(batch) > 0 {
		if err := reader.Append(batch); err != nil {
			return fmt.Errorf("insert final batch (%d rows): %w", len(batch), err)
		}
		total += len(batch)
	}

	// Read one row back: the migration's verification is the same query
	// path the console will use, not a store-internal checksum.
	probe, err := src.Search(logstore.Filter{Limit: 1})
	if err == nil && len(probe.Entries) > 0 {
		want := probe.Entries[0]
		check, err := reader.Search(logstore.Filter{Instance: want.Instance, FromMS: want.TimeMS, ToMS: want.TimeMS, Limit: 1})
		if err == nil && len(check.Entries) > 0 {
			log.Info("verified", "row_time", time.UnixMilli(want.TimeMS).Format(time.RFC3339), "line_prefix", linePrefix(want.Line))
		} else {
			log.Warn("verification read back nothing for the newest row; the data may still be settling, query the console before flipping server.yaml")
		}
	}

	fmt.Fprintf(os.Stdout, "migrated %d rows to %s\n", total, url)
	fmt.Fprintf(os.Stdout, "next: save %s as the Log storage endpoint in Settings > Integrations (or set logs_victorialogs_url in server.yaml)\n", url)
	fmt.Fprintf(os.Stdout, "the source %s was not modified; archive it by hand when the console reads correctly\n", dbPath)
	return nil
}

// linePrefix keeps the verification log short.
func linePrefix(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 40 {
		return s[:40] + "..."
	}
	return s
}
