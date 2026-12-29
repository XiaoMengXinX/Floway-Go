package httpx

import (
	"bytes"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const (
	maxChunkSizeLine = 1024
	maxTrailerBytes  = 65536
)

type chunkState int

const (
	chunkSize chunkState = iota
	chunkData
	chunkDataEnd
	chunkTrailers
)

// chunkedReader decodes the chunked transfer coding incrementally. It stops
// reading src at the end of the trailer section.
type chunkedReader struct {
	src       *buffered
	state     chunkState
	remaining uint64 // of the current chunk
	trailers  int    // bytes of trailer lines consumed
	err       error
}

func (r *chunkedReader) Read(p []byte) (int, error) {
	if len(p) == 0 || r.err != nil {
		return 0, r.err
	}
	n, err := r.read(p)
	r.err = err
	return n, err
}

func (r *chunkedReader) read(p []byte) (int, error) {
	for {
		switch r.state {
		case chunkSize:
			line, err := r.line(maxChunkSizeLine, "EOF in size", func() error {
				return chunkedError(CodeChunkTooLong, "size line exceeded 1024 bytes")
			})
			if err != nil {
				return 0, err
			}
			if r.remaining, err = parseChunkSize(line); err != nil {
				return 0, err
			}
			r.state = chunkData
			if r.remaining == 0 {
				r.state = chunkTrailers
			}
		case chunkData:
			if uint64(len(p)) > r.remaining {
				p = p[:r.remaining]
			}
			n, err := r.src.Read(p)
			if r.remaining -= uint64(n); r.remaining == 0 {
				r.state = chunkDataEnd
				err = nil
			}
			if isEOF(err) {
				err = chunkedError(CodeEOF, "EOF mid-data")
			}
			if n > 0 || err != nil {
				return n, err
			}
		case chunkDataEnd:
			if err := r.fill(2, "EOF before CRLF after data"); err != nil {
				return 0, err
			}
			if string(r.src.buf[:2]) != crlf {
				return 0, chunkedError(CodeChunkBadSize, "missing CRLF after data")
			}
			r.src.discard(2)
			r.state = chunkSize
		case chunkTrailers:
			line, err := r.line(maxTrailerBytes-r.trailers, "EOF in trailers", errTrailersTooLong)
			if err != nil {
				return 0, err
			}
			if len(line) == 0 {
				return 0, io.EOF
			}
			if r.trailers += len(line) + len(crlf); r.trailers > maxTrailerBytes {
				return 0, errTrailersTooLong()
			}
		}
	}
}

// line consumes a line of at most limit bytes, returned without its CRLF and
// valid until the next read.
func (r *chunkedReader) line(limit int, eof string, tooLong func() error) ([]byte, error) {
	searched := 0
	for {
		if i := bytes.Index(r.src.buf[searched:], []byte(crlf)); i >= 0 {
			line := r.src.buf[:searched+i]
			if len(line) > limit {
				return nil, tooLong()
			}
			r.src.discard(len(line) + len(crlf))
			return line, nil
		}
		if len(r.src.buf) > limit {
			return nil, tooLong()
		}
		searched = max(0, len(r.src.buf)-1)
		if err := r.fill(len(r.src.buf)+1, eof); err != nil {
			return nil, err
		}
	}
}

// fill reads until n bytes are buffered.
func (r *chunkedReader) fill(n int, eof string) error {
	for len(r.src.buf) < n {
		if err := r.src.more(); isEOF(err) {
			return chunkedError(CodeEOF, eof)
		} else if err != nil {
			return err
		}
	}
	return nil
}

func chunkedError(code ProtocolErrorCode, message string) error {
	return &ProtocolError{Message: "chunked: " + message, Code: code}
}

func errTrailersTooLong() error {
	return chunkedError(CodeTrailersTooLong, "trailers exceeded 65536 bytes")
}

func parseChunkSize(line []byte) (uint64, error) {
	text := decodeUTF8Lossy(line)
	digits, _, _ := strings.Cut(text, ";")
	digits = jsonx.Trim(digits)
	if digits == "" || strings.Trim(digits, "0123456789abcdefABCDEF") != "" {
		return 0, chunkedError(CodeChunkBadSize, "bad size line "+jsonx.Quote(text))
	}
	size, err := strconv.ParseUint(digits, 16, 64)
	if err != nil || len(digits) > 16 {
		return 0, chunkedError(CodeChunkBadSize, "size line exceeds 64-bit chunk size")
	}
	return size, nil
}

// decodeUTF8Lossy decodes like a non-fatal TextDecoder: a leading byte order
// mark is dropped, and each maximal prefix of an invalid sequence becomes one
// replacement character.
func decodeUTF8Lossy(data []byte) string {
	data = bytes.TrimPrefix(data, []byte("\uFEFF"))
	if utf8.Valid(data) {
		return string(data)
	}
	var text strings.Builder
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		if r == utf8.RuneError && size == 1 {
			for size < len(data) && !utf8.FullRune(data[:size]) {
				size++
			}
			// The last byte added made the sequence invalid; it starts anew.
			if size > 1 && utf8.FullRune(data[:size]) {
				size--
			}
		}
		text.WriteRune(r)
		data = data[size:]
	}
	return text.String()
}
