package diagnostics

import (
	"context"
	"io"
	"math"
	"os"
	"time"
)

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

func closeFiles(files []*os.File) {
	for _, f := range files {
		_ = f.Close()
	}
}

// openLogWindow opens the generations (given newest first) that can hold a
// line of the window, oldest first.
func openLogWindow(files []string, from time.Time) []*os.File {
	var out []*os.File
	for i := len(files) - 1; i >= 0; i-- {
		info, err := os.Stat(files[i])
		if err != nil || info.ModTime().Before(from) {
			continue // a generation last written before the window holds nothing in it
		}
		if f, err := os.Open(files[i]); err == nil {
			out = append(out, f)
		}
	}
	return out
}

// filterFiles writes the lines of the opened generations that lie in the
// window, each read from its start.
func filterFiles(ctx context.Context, files []*os.File, w io.Writer, from, to time.Time, max int64) (int64, bool, error) {
	var written int64
	for _, f := range files {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return written, false, err
		}
		n, truncated, err := filterLogWindow(ctxReader{ctx, f}, w, from, to, max-written)
		written += n
		if err != nil || truncated {
			return written, truncated, err
		}
	}
	return written, false, nil
}

// dropOldest leaves out whole lines from the start of what it is given
// until need bytes are gone, and passes the rest on when out is set.
type dropOldest struct {
	out           io.Writer
	need, dropped int64
}

func (d *dropOldest) Write(line []byte) (int, error) {
	if d.dropped < d.need {
		d.dropped += int64(len(line))
		return len(line), nil
	}
	if d.out != nil {
		return d.out.Write(line)
	}
	return len(line), nil
}

// measureNewest reads the window's lines of the opened generations into
// sink (all of them, whatever the bound) and answers how much of the window
// fits max when its oldest lines are left out: kept bytes after skip bytes.
// A log cut at its bound keeps its newest lines, which are the ones a
// collection is made for.
func measureNewest(ctx context.Context, files []*os.File, sink io.Writer, from, to time.Time, max int64) (kept, skip int64, err error) {
	total, _, err := filterFiles(ctx, files, sink, from, to, math.MaxInt64)
	if err != nil || total <= max {
		return total, 0, err
	}
	oldest := &dropOldest{need: total - max}
	if _, _, err := filterFiles(ctx, files, oldest, from, to, total); err != nil {
		return 0, 0, err
	}
	return total - oldest.dropped, oldest.dropped, nil
}

// writeNewest writes what measureNewest measured: the window's lines after
// the first skip bytes, up to kept bytes. The generations only grow, so the
// lines are the ones that were measured.
func writeNewest(ctx context.Context, files []*os.File, w io.Writer, from, to time.Time, kept, skip int64) (int64, error) {
	oldest := &dropOldest{out: w, need: skip}
	n, _, err := filterFiles(ctx, files, oldest, from, to, skip+kept)
	return n - oldest.dropped, err
}

// logWindow writes the lines of a log's generations (given newest first)
// that lie in the window, oldest first; when they exceed max the newest are
// kept.
func logWindow(ctx context.Context, files []string, w io.Writer, from, to time.Time, max int64) (int64, bool, error) {
	opened := openLogWindow(files, from)
	defer closeFiles(opened)
	kept, skip, err := measureNewest(ctx, opened, io.Discard, from, to, max)
	if err != nil {
		return 0, false, err
	}
	n, err := writeNewest(ctx, opened, w, from, to, kept, skip)
	return n, skip > 0, err
}
