package victoriaproc

import (
	"bytes"
	"strings"
	"sync"
)

// tailLimit is how many lines of child stderr are kept for diagnosis. Both
// binaries print their startup failure in a handful of lines, and the last
// one names the cause.
const tailLimit = 16

// maxPartialLine bounds a line that has not ended yet, so a binary that never
// emits a newline cannot grow the buffer without limit.
const maxPartialLine = 64 << 10

// tailBuffer keeps the last lines a child wrote to stderr so a failed start
// can quote them. It is the only place the process output is retained; every
// line also goes to the log as it arrives.
type tailBuffer struct {
	mu    sync.Mutex
	lines []string
}

func (t *tailBuffer) add(line string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lines = append(t.lines, line)
	if len(t.lines) > tailLimit {
		t.lines = t.lines[len(t.lines)-tailLimit:]
	}
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.Join(t.lines, "\n")
}

// lineWriter turns a child's output into log records, one per line, and feeds
// the stderr tail as it goes.
//
// It is an io.Writer rather than a pipe reader on purpose: with StdoutPipe the
// caller must drain before Wait, and this supervisor has to call Wait to learn
// that the process died. Handing exec an io.Writer makes Wait wait for the
// copies, so no output is lost between the exit and the diagnosis.
type lineWriter struct {
	p       *Proc
	tail    *tailBuffer
	stream  string
	mu      sync.Mutex
	partial []byte
}

func (w *lineWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.partial = append(w.partial, b...)
	for {
		i := bytes.IndexByte(w.partial, '\n')
		if i < 0 {
			break
		}
		w.emit(string(w.partial[:i]))
		w.partial = w.partial[i+1:]
	}
	if len(w.partial) > maxPartialLine {
		w.partial = w.partial[len(w.partial)-maxPartialLine:]
	}
	return len(b), nil
}

// flush records a trailing line that never got its newline.
func (w *lineWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.partial) > 0 {
		w.emit(string(w.partial))
		w.partial = nil
	}
}

func (w *lineWriter) emit(line string) {
	line = strings.TrimRight(line, "\r")
	if w.tail != nil {
		w.tail.add(line)
	}
	w.p.log.Info(line, "source", w.p.opts.Kind, "stream", w.stream)
}
