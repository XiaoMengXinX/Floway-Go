package proxy

import (
	"bufio"
	"fmt"
	"io"
)

// readBufferBytes is the size of a single read from a transport. It is that of
// Node.js, since in a few places it matters what is received together.
const readBufferBytes = 64 << 10

// exactReader reads pieces of known length.
type exactReader struct {
	src   *bufio.Reader
	label string // of error messages
}

func newExactReader(src io.Reader, label string) *exactReader {
	return &exactReader{bufio.NewReaderSize(src, readBufferBytes), label}
}

// read returns the next n bytes. The end of the source is an error, and the
// bytes before it are lost.
func (r *exactReader) read(n int) ([]byte, error) {
	data := make([]byte, n)
	got, err := io.ReadFull(r.src, data)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return nil, fmt.Errorf("%s: EOF, want %d got %d", r.label, n, got)
	}
	if err != nil {
		return nil, err
	}
	return data, nil
}
