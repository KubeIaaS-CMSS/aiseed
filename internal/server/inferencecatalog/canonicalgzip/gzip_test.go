package canonicalgzip

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"sync"
	"testing"
	"time"
)

// TestWriterMatchesPinnedGo126Vectors guards that canonicalgzip produces the
// exact RFC 1952 + Go 1.26 level-6 DEFLATE byte stream across Go toolchains.
// Expected lengths and SHA-256 digests were recorded from Go 1.26.12 stdlib
// compress/gzip.NewWriter with ModTime=Unix(0,0), OS=255.
func TestWriterMatchesPinnedGo126Vectors(t *testing.T) {
	yamlText := bytes.Repeat([]byte("schema_version: 3\npublished_at: 2026-08-31T00:00:00Z\nmodels: 1\nspecs: 1\n"), 20)

	var multi bytes.Buffer
	for i := range 2400 {
		fmt.Fprintf(&multi, "models/org/model-%04d/model.yaml: engine=vllm quant=bf16 tp=%d\n", i, (i%8)+1)
	}

	incompressible := make([]byte, 32768)
	if _, err := rand.New(rand.NewSource(42)).Read(incompressible); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		input   []byte
		wantLen int
		wantSHA string
	}{
		{
			name:    "empty",
			input:   nil,
			wantLen: 23,
			wantSHA: "30e6fa98fb48c2b132824d1ac5e2243c0be9e9082ff32598d34d7687ca7f6c7f",
		},
		{
			name:    "one-byte",
			input:   []byte("x"),
			wantLen: 25,
			wantSHA: "11d76840a24889955a5c1add75628adb61bd475afeae382d490d973a40b27ff4",
		},
		{
			name:    "repeated-yaml",
			input:   yamlText,
			wantLen: 103,
			wantSHA: "02205e53050bdfb789e15af85e4d61b78940012948d8d7aa55e7212b7f538cc7",
		},
		{
			name:    "multi-block-sliding-window",
			input:   multi.Bytes(),
			wantLen: 7103,
			wantSHA: "42448b5c2288e0f018ea5ef343a1fefedb444a8ff90d272763c8288b780c8708",
		},
		{
			name:    "incompressible-stored-block",
			input:   incompressible,
			wantLen: 32801,
			wantSHA: "968b83513e18abf59a5f850807d7f24a82aecb452bf98ed58e61a13b589af508",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var bulk bytes.Buffer
			w := NewWriter(&bulk)
			if len(tc.input) > 0 {
				if n, err := w.Write(tc.input); err != nil || n != len(tc.input) {
					t.Fatalf("bulk Write: n=%d err=%v", n, err)
				}
			}
			if err := w.Close(); err != nil {
				t.Fatalf("bulk Close: %v", err)
			}
			// Second Close must be a no-op.
			if err := w.Close(); err != nil {
				t.Fatalf("second Close: %v", err)
			}
			gotSum := sha256.Sum256(bulk.Bytes())
			gotHex := hex.EncodeToString(gotSum[:])
			if bulk.Len() != tc.wantLen || gotHex != tc.wantSHA {
				t.Fatalf("canonical gzip = %d bytes %s, want %d bytes %s", bulk.Len(), gotHex, tc.wantLen, tc.wantSHA)
			}

			// Chunked writes must yield the exact same compressed stream.
			var chunked bytes.Buffer
			cw := NewWriter(&chunked)
			for off := 0; off < len(tc.input); {
				step := min(17, len(tc.input)-off)
				if _, err := cw.Write(tc.input[off : off+step]); err != nil {
					t.Fatalf("chunked Write at %d: %v", off, err)
				}
				off += step
			}
			if err := cw.Close(); err != nil {
				t.Fatalf("chunked Close: %v", err)
			}
			if !bytes.Equal(bulk.Bytes(), chunked.Bytes()) {
				t.Fatalf("chunked output differs from bulk output (%d vs %d bytes)", chunked.Len(), bulk.Len())
			}

			// Standard compress/gzip.Reader must decode the stream and observe
			// the canonical RFC 1952 header fields.
			gr, err := gzip.NewReader(bytes.NewReader(bulk.Bytes()))
			if err != nil {
				t.Fatalf("gzip.NewReader: %v", err)
			}
			if !gr.Header.ModTime.IsZero() && !gr.Header.ModTime.Equal(time.Unix(0, 0).UTC()) {
				t.Fatalf("unexpected header ModTime=%v", gr.Header.ModTime)
			}
			if gr.Header.OS != 255 {
				t.Fatalf("header OS=%d, want 255", gr.Header.OS)
			}
			decoded, err := io.ReadAll(gr)
			if err != nil {
				t.Fatalf("ReadAll: %v", err)
			}
			if err := gr.Close(); err != nil {
				t.Fatalf("gzip.Reader.Close: %v", err)
			}
			if !bytes.Equal(decoded, tc.input) {
				t.Fatalf("round-trip mismatch: got %d bytes, want %d bytes", len(decoded), len(tc.input))
			}
		})
	}
}

// TestWriterMatchesPinnedGo126HashOffsetRebaseVector exercises inputs larger
// than maxHashOffset (16 MiB), which catalog packages up to 64 MiB expanded
// can reach, verifying the hash-chain rebase path matches Go 1.26.12 bit-for-bit.
func TestWriterMatchesPinnedGo126HashOffsetRebaseVector(t *testing.T) {
	const (
		chunks  = 272 // 272 * 64 KiB = 17 MiB > maxHashOffset (16 MiB)
		wantLen = 105204
		wantSHA = "6dda3510b0448537ae4841afc0e7df9863ce6800647908a0a4732022c4e51086"
	)

	var compressed bytes.Buffer
	w := NewWriter(&compressed)
	inputHash := sha256.New()
	chunk := make([]byte, 64*1024)
	for i := range chunks {
		for j := range chunk {
			chunk[j] = byte((i*31 + j*17 + (j >> 4)) & 0xff)
		}
		_, _ = inputHash.Write(chunk)
		if n, err := w.Write(chunk); err != nil || n != len(chunk) {
			t.Fatalf("Write chunk %d: n=%d err=%v", i, n, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	gotSum := sha256.Sum256(compressed.Bytes())
	gotHex := hex.EncodeToString(gotSum[:])
	if compressed.Len() != wantLen || gotHex != wantSHA {
		t.Fatalf("17 MiB canonical gzip = %d bytes %s, want %d bytes %s", compressed.Len(), gotHex, wantLen, wantSHA)
	}

	gr, err := gzip.NewReader(bytes.NewReader(compressed.Bytes()))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	decodedHash := sha256.New()
	n, err := io.Copy(decodedHash, gr)
	if err != nil {
		t.Fatalf("decompress: %v", err)
	}
	if err := gr.Close(); err != nil {
		t.Fatalf("gzip.Reader.Close: %v", err)
	}
	if n != int64(chunks*len(chunk)) {
		t.Fatalf("decoded length = %d, want %d", n, chunks*len(chunk))
	}
	if !bytes.Equal(decodedHash.Sum(nil), inputHash.Sum(nil)) {
		t.Fatal("decompressed 17 MiB payload differs from input")
	}
}

func TestWriterPropagatesUnderlyingErrorsAndWriteAfterClose(t *testing.T) {
	boom := errors.New("write failed")
	payload := bytes.Repeat([]byte("abcd1234"), 200)

	// Measure how many underlying Write calls a complete stream makes so we
	// fail every write position including header, body, final block, and footer.
	counter := &failingWriter{limit: -1}
	probe := NewWriter(counter)
	if _, err := probe.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
	if counter.writes < 4 {
		t.Fatalf("expected at least 4 underlying writes (header, body, eof, footer), got %d", counter.writes)
	}

	for failAfter := range counter.writes {
		t.Run(fmt.Sprintf("fail-after-%d-writes", failAfter), func(t *testing.T) {
			sink := &failingWriter{limit: failAfter, err: boom}
			w := NewWriter(sink)
			_, writeErr := w.Write(payload)
			closeErr := w.Close()
			if !errors.Is(writeErr, boom) && !errors.Is(closeErr, boom) {
				t.Fatalf("underlying error lost: writeErr=%v closeErr=%v", writeErr, closeErr)
			}
			// Sticky error must persist on subsequent Write and Close calls.
			if _, err := w.Write([]byte("more")); !errors.Is(err, boom) {
				t.Fatalf("sticky Write error = %v, want %v", err, boom)
			}
			if err := w.Close(); !errors.Is(err, boom) {
				t.Fatalf("sticky Close error = %v, want %v", err, boom)
			}
		})
	}

	t.Run("zero-write-close-failure", func(t *testing.T) {
		sink := &failingWriter{limit: 0, err: boom}
		w := NewWriter(sink)
		if err := w.Close(); !errors.Is(err, boom) {
			t.Fatalf("empty Close error = %v, want %v", err, boom)
		}
		if err := w.Close(); !errors.Is(err, boom) {
			t.Fatalf("repeated empty Close error = %v, want %v", err, boom)
		}
	})

	t.Run("write-after-close", func(t *testing.T) {
		var buf bytes.Buffer
		w := NewWriter(&buf)
		if _, err := w.Write([]byte("hello")); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte("after")); !errors.Is(err, errWriterClosed) {
			t.Fatalf("Write after Close error = %v, want %v", err, errWriterClosed)
		}
		if _, err := w.Write([]byte("again")); !errors.Is(err, errWriterClosed) {
			t.Fatalf("second Write after Close error = %v, want %v", err, errWriterClosed)
		}
	})
}

func TestWriterConcurrentSafety(t *testing.T) {
	input := bytes.Repeat([]byte("schema_version: 3\npublished_at: 2026-08-31T00:00:00Z\nmodels: 1\nspecs: 1\n"), 20)
	const wantSHA = "02205e53050bdfb789e15af85e4d61b78940012948d8d7aa55e7212b7f538cc7"

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var buf bytes.Buffer
			w := NewWriter(&buf)
			if _, err := w.Write(input); err != nil {
				errs <- err
				return
			}
			if err := w.Close(); err != nil {
				errs <- err
				return
			}
			sum := sha256.Sum256(buf.Bytes())
			if got := hex.EncodeToString(sum[:]); got != wantSHA {
				errs <- fmt.Errorf("concurrent digest = %s, want %s", got, wantSHA)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

type failingWriter struct {
	writes int
	limit  int
	err    error
}

func (f *failingWriter) Write(p []byte) (int, error) {
	if f.limit >= 0 && f.writes >= f.limit {
		return 0, f.err
	}
	f.writes++
	return len(p), nil
}
