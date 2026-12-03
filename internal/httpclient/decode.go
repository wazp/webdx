package httpclient

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"fmt"
	"io"
	"strings"
)

// DecodeBody decodes a kept (encoded) body for parsing. Only gzip, deflate
// and identity are supported; request documents with AcceptEncoding
// "gzip" to stay within that set. Output is capped at limit bytes to guard
// against compression bombs.
func DecodeBody(r *Response, limit int64) ([]byte, error) {
	enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
	var rd io.Reader
	switch enc {
	case "", "identity":
		return r.Body, nil
	case "gzip", "x-gzip":
		gz, err := gzip.NewReader(bytes.NewReader(r.Body))
		if err != nil {
			return nil, fmt.Errorf("decoding gzip body: %w", err)
		}
		defer gz.Close()
		rd = gz
	case "deflate":
		if zr, err := zlib.NewReader(bytes.NewReader(r.Body)); err == nil {
			defer zr.Close()
			rd = zr
		} else {
			rd = flate.NewReader(bytes.NewReader(r.Body))
		}
	default:
		return nil, fmt.Errorf("cannot decode Content-Encoding %q", enc)
	}
	b, err := io.ReadAll(io.LimitReader(rd, limit))
	if err != nil && len(b) == 0 {
		return nil, fmt.Errorf("decoding %s body: %w", enc, err)
	}
	return b, nil
}
