package hub

import (
	"aiseed.ai/aiseed/internal/proto"
	"encoding/json"
	"errors"
	"io"
)

// readStreamHeader reads the one-line JSON stream header prefixing every stream.
func readStreamHeader(r io.Reader) (proto.StreamHeader, error) {
	// Read a single line without consuming past it: the ctrl stream then carries
	// JSON Lines, so we use a byte-at-a-time read until '\n'. Headers are tiny.
	var hdr proto.StreamHeader
	line, err := readLine(r)
	if err != nil {
		return hdr, err
	}
	err = json.Unmarshal(line, &hdr)
	return hdr, err
}

func readLine(r io.Reader) ([]byte, error) {
	var buf []byte
	one := make([]byte, 1)
	for {
		n, err := r.Read(one)
		if n > 0 {
			if one[0] == '\n' {
				return buf, nil
			}
			buf = append(buf, one[0])
			if len(buf) > 64*1024 {
				return nil, errors.New("stream header too long")
			}
		}
		if err != nil {
			if err == io.EOF && len(buf) > 0 {
				return buf, nil
			}
			return nil, err
		}
	}
}
