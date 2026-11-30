package proxy

import (
	"bytes"
	"errors"
	"io"
	"os"
	"sync"
	"sync/atomic"
)

var replayBudget atomic.Int64

type replayBody struct {
	mem        []byte
	file       *os.File
	size       int64
	budgetHeld int64
	once       sync.Once
}

func newReplayBody(data []byte, maxBody int64) (*replayBody, error) {
	if maxBody > 0 && int64(len(data)) > maxBody {
		return nil, tooLarge(maxBody)
	}
	b := &replayBody{size: int64(len(data))}
	if len(data) <= bodyMemoryThreshold && reserveReplayBytes(int64(len(data))) {
		b.mem = append([]byte(nil), data...)
		b.budgetHeld = int64(len(data))
		return b, nil
	}
	// A body larger than the threshold, or one the budget had no room for,
	// costs a temporary file and the disk I/O that comes with it.
	reason := spoolThreshold
	if len(data) <= bodyMemoryThreshold {
		reason = spoolBudget
	}
	f, err := createSpoolFile()
	if err != nil {
		return nil, err
	}
	if err := writeSpool(f, data); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return nil, err
	}
	if err := rewindSpool(f); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return nil, err
	}
	noteSpooled(reason, int64(len(data)))
	b.file = f
	return b, nil
}

func newReplayBodyFromReader(r io.Reader, maxBody int64) (*replayBody, error) {
	writer := newReplayWriter(maxBody)
	_, err := io.Copy(writer, r)
	if err != nil {
		writer.Abort()
		return nil, err
	}
	return writer.Close()
}

// replayWriter keeps small bodies in memory and switches to a temporary file
// as soon as the memory threshold is crossed. It deliberately exposes only a
// Writer so callers never need a second full-body buffer while transforming a
// request.
type replayWriter struct {
	mem     bytes.Buffer
	file    *os.File
	size    int64
	maxBody int64
	// spill is why the body left memory, for the counter Close reports
	// (spoolThreshold or spoolBudget).
	spill string
}

func newReplayWriter(maxBody int64) *replayWriter {
	return &replayWriter{maxBody: maxBody}
}

func (w *replayWriter) Write(p []byte) (int, error) {
	if w.maxBody > 0 && w.size+int64(len(p)) > w.maxBody {
		return 0, tooLarge(w.maxBody)
	}
	if w.file == nil && w.size+int64(len(p)) <= bodyMemoryThreshold {
		n, err := w.mem.Write(p)
		w.size += int64(n)
		return n, err
	}
	if w.file == nil {
		f, err := createSpoolFile()
		if err != nil {
			return 0, err
		}
		if err := writeSpool(f, w.mem.Bytes()); err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
			return 0, err
		}
		w.file, w.spill = f, spoolThreshold
		w.mem.Reset()
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *replayWriter) Close() (*replayBody, error) {
	if w.file != nil {
		if err := rewindSpool(w.file); err != nil {
			name := w.file.Name()
			_ = w.file.Close()
			_ = os.Remove(name)
			return nil, err
		}
		reason := w.spill
		if reason == "" {
			reason = spoolThreshold
		}
		noteSpooled(reason, w.size)
		return &replayBody{file: w.file, size: w.size}, nil
	}
	data := w.mem.Bytes()
	if reserveReplayBytes(int64(len(data))) {
		return &replayBody{mem: data, size: int64(len(data)), budgetHeld: int64(len(data))}, nil
	}
	f, err := createSpoolFile()
	if err != nil {
		return nil, err
	}
	if err := writeSpool(f, data); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return nil, err
	}
	if err := rewindSpool(f); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return nil, err
	}
	noteSpooled(spoolBudget, int64(len(data)))
	return &replayBody{file: f, size: int64(len(data))}, nil
}

func (w *replayWriter) Abort() {
	if w == nil || w.file == nil {
		return
	}
	name := w.file.Name()
	_ = w.file.Close()
	_ = os.Remove(name)
	w.file = nil
}

// createSpoolFile opens the temporary file a body that left memory is kept
// in. A refusal (a full disk, no permission) is counted: every one of them
// fails the request that needed it, so /metrics must show the disk that said
// no rather than only the requests that failed later.
//
// The file stays owned by the caller: replayBody.Close removes it, and the
// spill itself is counted by noteSpooled once the caller knows the body's
// size.
func createSpoolFile() (*os.File, error) {
	f, err := os.CreateTemp("", "aiseed-proxy-body-*")
	if err != nil {
		noteSpoolError()
		return nil, err
	}
	return f, nil
}

// writeSpool writes to a spool file, counting a failed write.
func writeSpool(f *os.File, data []byte) error {
	if _, err := f.Write(data); err != nil {
		noteSpoolError()
		return err
	}
	return nil
}

// rewindSpool puts a spool file back at its start for reading, counting a
// failed seek.
func rewindSpool(f *os.File) error {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		noteSpoolError()
		return err
	}
	return nil
}

func reserveReplayBytes(n int64) bool {
	if n <= 0 {
		return true
	}
	for {
		old := replayBudget.Load()
		if old+n > bodyMemoryBudget {
			return false
		}
		if replayBudget.CompareAndSwap(old, old+n) {
			return true
		}
	}
}

func (b *replayBody) NewReader() io.ReadCloser {
	if b == nil {
		return io.NopCloser(bytes.NewReader(nil))
	}
	if b.mem != nil {
		return io.NopCloser(bytes.NewReader(b.mem))
	}
	if b.file == nil {
		return io.NopCloser(bytes.NewReader(nil))
	}
	return io.NopCloser(io.NewSectionReader(b.file, 0, b.size))
}

func (b *replayBody) newReadSeeker() io.ReadSeeker {
	if b == nil {
		return bytes.NewReader(nil)
	}
	if b.mem != nil {
		return bytes.NewReader(b.mem)
	}
	if b.file == nil {
		return bytes.NewReader(nil)
	}
	return io.NewSectionReader(b.file, 0, b.size)
}

func (b *replayBody) Close() error {
	if b == nil {
		return nil
	}
	var err error
	b.once.Do(func() {
		if b.budgetHeld > 0 {
			replayBudget.Add(-b.budgetHeld)
			b.budgetHeld = 0
		}
		if b.file != nil {
			name := b.file.Name()
			if e := b.file.Close(); e != nil {
				err = e
			}
			if e := os.Remove(name); e != nil && !errors.Is(e, os.ErrNotExist) && err == nil {
				err = e
			}
		}
	})
	return err
}
