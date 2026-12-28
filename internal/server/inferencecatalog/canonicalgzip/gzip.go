// Copyright 2010 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package canonicalgzip writes RFC 1952 gzip streams with a frozen,
// toolchain-independent DEFLATE encoder.
//
// Inference catalog packages are content-addressed by the SHA-256 of their
// packed .tar.gz stream. Go's standard library compress/flate does not promise
// byte-identical output across Go releases (Go 1.27 replaced the level-6
// encoder, changing compressed bytes for identical tar input). This package
// freezes the Go 1.26 default-level (6) encoder and zero-timestamp header so
// identical package trees produce the exact same archive bytes and digest on
// every Go toolchain.
package canonicalgzip

import (
	"encoding/binary"
	"hash/crc32"
	"io"
)

// canonicalHeader is the RFC 1952 header emitted by Go's compress/gzip.Writer
// with default compression, ModTime=Unix(0,0), OS=255, and no optional fields.
var canonicalHeader = [10]byte{
	0x1f, 0x8b, // ID1, ID2
	0x08,       // CM = deflate
	0x00,       // FLG = none
	0, 0, 0, 0, // MTIME = 0
	0x00, // XFL = default
	0xff, // OS = unknown (255)
}

// Writer is an io.WriteCloser that writes a canonical RFC 1952 gzip stream.
type Writer struct {
	w           io.Writer
	wroteHeader bool
	closed      bool
	buf         [8]byte
	compressor  compressor
	digest      uint32
	size        uint32
	err         error
}

// NewWriter returns a Writer emitting canonical gzip bytes to w.
func NewWriter(w io.Writer) *Writer {
	return &Writer{w: w}
}

// Write compresses p into the canonical gzip stream.
func (z *Writer) Write(p []byte) (int, error) {
	if z.err != nil {
		return 0, z.err
	}
	if !z.wroteHeader {
		z.wroteHeader = true
		if _, z.err = z.w.Write(canonicalHeader[:]); z.err != nil {
			return 0, z.err
		}
		z.compressor.init(z.w)
	}
	z.size += uint32(len(p))
	z.digest = crc32.Update(z.digest, crc32.IEEETable, p)
	var n int
	n, z.err = z.compressor.write(p)
	return n, z.err
}

// Close flushes pending compressed bytes and writes the RFC 1952 footer.
func (z *Writer) Close() error {
	if z.err != nil {
		return z.err
	}
	if z.closed {
		return nil
	}
	z.closed = true
	if !z.wroteHeader {
		if _, err := z.Write(nil); err != nil {
			return err
		}
	}
	if z.err = z.compressor.close(); z.err != nil {
		return z.err
	}
	binary.LittleEndian.PutUint32(z.buf[:4], z.digest)
	binary.LittleEndian.PutUint32(z.buf[4:8], z.size)
	_, z.err = z.w.Write(z.buf[:8])
	return z.err
}
