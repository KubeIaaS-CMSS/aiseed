package tsdbvm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// errSpoolFull says the spool's size ceiling was reached: the batch must be
// dropped (and counted) rather than written.
var errSpoolFull = errors.New("tsdbvm: spool size limit reached")

// spool parks encoded import payloads that could not be delivered, and
// replays them in write order once VM answers again (ADR 0085 decision 5).
//
// Files are named <unixNano>-<samples>.import, so lexical order is write
// order and the sample count survives a restart. Replay deletes a file only
// after VM accepted its exact bytes: a crash between accept and delete
// re-sends the same payload, which VM treats as the same samples at the same
// timestamps (last write wins, not a duplicate series).
type spool struct {
	dir      string
	maxBytes int64

	mu       sync.Mutex
	replayMu sync.Mutex
	stopped  bool
	// wake signals the replay loop that a file arrived.
	wake chan struct{}
	done chan struct{}
	// onDeliver is how a parked payload reaches VM (set by startReplay);
	// onReplayed counts the samples a replay delivered.
	onDeliver  func(payload []byte) error
	onReplayed func(samples uint64)
}

func newSpool(dir string, maxBytes int64) *spool {
	if maxBytes <= 0 {
		maxBytes = defaultSpoolMax
	}
	sp := &spool{
		dir:      dir,
		maxBytes: maxBytes,
		wake:     make(chan struct{}, 1),
		done:     make(chan struct{}),
	}
	return sp
}

// park writes one payload to a spool file, refusing when the ceiling would
// be exceeded. It wakes the replay loop on success.
func (s *spool) park(payload []byte, samples int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return errors.New("tsdbvm: spool stopped")
	}
	size, _ := s.sizeLocked()
	if size+int64(len(payload)) > s.maxBytes {
		return errSpoolFull
	}
	if err := os.MkdirAll(s.dir, 0o750); err != nil {
		return fmt.Errorf("tsdbvm: create spool dir: %w", err)
	}
	name := fmt.Sprintf("%020d-%08d.import", time.Now().UnixNano(), samples)
	// O_EXCL: two parks in the same nanosecond must not overwrite each other.
	f, err := os.OpenFile(filepath.Join(s.dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		return fmt.Errorf("tsdbvm: park batch: %w", err)
	}
	if _, err := f.Write(payload); err != nil {
		f.Close()
		os.Remove(filepath.Join(s.dir, name))
		return fmt.Errorf("tsdbvm: park batch: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(filepath.Join(s.dir, name))
		return fmt.Errorf("tsdbvm: park batch: %w", err)
	}
	s.wakeNow()
	return nil
}

// wakeNow nudges the replay loop without blocking: a second pending nudge
// collapses into the one buffered signal.
func (s *spool) wakeNow() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// startReplay begins the background replay loop. The store calls it once it
// is constructed; replay no-ops while the endpoint is empty.
func (s *spool) startReplay(deliver func([]byte) error, onReplayed func(uint64), interval time.Duration) {
	s.onDeliver = deliver
	s.onReplayed = onReplayed
	go s.replayLoop(interval)
}

func (s *spool) replayLoop(interval time.Duration) {
	defer close(s.done)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.wake:
		case <-ticker.C:
		}
		s.replayOnce()
		s.mu.Lock()
		stopped := s.stopped
		s.mu.Unlock()
		if stopped {
			return
		}
	}
}

// replayOnce delivers parked files oldest-first, stopping at the first
// retryable failure (VM is still down; the next tick tries again).
func (s *spool) replayOnce() {
	s.replayMu.Lock()
	defer s.replayMu.Unlock()
	files, err := s.files()
	if err != nil || len(files) == 0 {
		return
	}
	for _, f := range files {
		payload, err := os.ReadFile(filepath.Join(s.dir, f.name))
		if err != nil {
			// A vanished file is another replay's success; move on.
			continue
		}
		if err := s.onDeliver(payload); err != nil {
			return // still down: keep the rest for later
		}
		os.Remove(filepath.Join(s.dir, f.name))
		s.noteReplayed(f.samples)
	}
}

// noteReplayed is set by the store so the counter lives with the rest.
func (s *spool) noteReplayed(n uint64) {
	if s.onReplayed != nil {
		s.onReplayed(n)
	}
}

// spoolFile is one parked batch.
type spoolFile struct {
	name    string
	size    int64
	samples uint64
}

// files lists the spool oldest-first.
func (s *spool) files() ([]spoolFile, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]spoolFile, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".import") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		f := spoolFile{name: e.Name(), size: info.Size()}
		// Name shape: <20-digit nanos>-<8-digit samples>.import
		if i := strings.LastIndex(e.Name(), "-"); i > 0 {
			if j := strings.Index(e.Name(), "."); j > i {
				if n, err := strconv.ParseUint(e.Name()[i+1:j], 10, 64); err == nil {
					f.samples = n
				}
			}
		}
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out, nil
}

// size reports the spool's on-disk size and file count.
func (s *spool) size() (int64, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sizeLocked()
}

func (s *spool) sizeLocked() (int64, int64) {
	files, _ := s.files()
	var total int64
	for _, f := range files {
		total += f.size
	}
	return total, int64(len(files))
}

// stop ends the replay loop and waits for it, bounded.
func (s *spool) stop() {
	s.mu.Lock()
	s.stopped = true
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
	if s.done != nil {
		select {
		case <-s.done:
		case <-time.After(5 * time.Second):
		}
	}
}
