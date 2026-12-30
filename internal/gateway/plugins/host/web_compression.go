package host

import (
	"bufio"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"hash/adler32"
	"io"
	"iter"
	"runtime"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
)

func compression(_ context.Context, a []any) (any, error) {
	format := str(a[0])
	if len(a) == 2 {
		return newCompressionStream(format, a[1] == true), nil
	}
	// The portable HTTP bindings pass a complete payload.
	var out bytes.Buffer
	if err := runCompression(format, a[2] == true, &out, bytes.NewReader(a[1].([]byte))); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func runCompression(format string, decode bool, out io.Writer, in io.Reader) error {
	if decode {
		return decompressTo(format, out, in)
	}
	var w io.WriteCloser
	switch format {
	case "gzip":
		w = gzip.NewWriter(out)
	case "deflate":
		w = zlib.NewWriter(out)
	case "deflate-raw":
		w, _ = flate.NewWriter(out, flate.DefaultCompression)
	}
	// An empty first write also emits the format header.
	if _, err := w.Write(nil); err != nil {
		return err
	}
	if _, err := io.Copy(w, in); err != nil {
		return err
	}
	return w.Close()
}

// Match Node zlib's output chunks. Larger writes can bypass bufio.Writer
// and publish the last chunk before its checksum has been verified.
const zlibChunkSize = 16 * 1024

func decompressTo(format string, out io.Writer, in io.Reader) error {
	if format == "gzip" {
		return httpx.CopyGzip(out, in, make([]byte, zlibChunkSize))
	}
	src := bufio.NewReader(in)
	var err error
	if format == "deflate" {
		err = unzlibTo(out, src)
	} else {
		err = inflateTo(out, src)
	}
	if err != nil {
		return err
	}
	_, err = src.ReadByte()
	if err == io.EOF {
		return nil
	}
	if err != nil {
		return err
	}
	return &httpx.FetchError{Code: "ERR_TRAILING_JUNK_AFTER_STREAM_END", Message: "Trailing junk found after the end of the compressed stream"}
}

// Deliver the final DEFLATE block before asking JS for the wrapper's trailer.
func inflateTo(out io.Writer, src *bufio.Reader) error {
	r := flate.NewReader(src)
	defer r.Close()
	_, err := io.CopyBuffer(out, r, make([]byte, zlibChunkSize))
	return err
}

func readCompressionField(src io.Reader, field []byte) error {
	_, err := io.ReadFull(src, field)
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

func unzlibTo(out io.Writer, src *bufio.Reader) error {
	var b [4]byte
	if err := readCompressionField(src, b[:2]); err != nil {
		return err
	}
	if b[0]&15 != 8 || b[0]>>4 > 7 || binary.BigEndian.Uint16(b[:2])%31 != 0 {
		return zlib.ErrHeader
	}
	if b[1]&0x20 != 0 {
		if err := readCompressionField(src, b[:]); err != nil {
			return err
		}
		return &httpx.FetchError{Code: "Z_NEED_DICT", Cause: errors.New("Missing dictionary")}
	}
	digest := adler32.New()
	if err := inflateTo(io.MultiWriter(digest, out), src); err != nil {
		return err
	}
	if err := readCompressionField(src, b[:]); err != nil {
		return err
	}
	if binary.BigEndian.Uint32(b[:]) != digest.Sum32() {
		return zlib.ErrChecksum
	}
	return nil
}

// The codec and the JS stream take turns. A nil yield requests another
// input chunk. A byte slice is valid until JS asks for the next output.
type compressionIO struct {
	input  []byte
	output *bufio.Writer
	eof    bool
	yield  func([]byte) bool
	err    error
}

func (s *compressionIO) Read(p []byte) (int, error) {
	for len(s.input) == 0 {
		s.input = nil
		if s.output != nil {
			if err := s.output.Flush(); err != nil {
				return 0, err
			}
		}
		if s.eof {
			return 0, io.EOF
		}
		if !s.yield(nil) {
			return 0, io.ErrClosedPipe
		}
	}
	n := copy(p, s.input)
	s.input = s.input[n:]
	return n, nil
}

func (s *compressionIO) Write(p []byte) (int, error) {
	if len(p) > 0 && !s.yield(p) {
		return 0, io.ErrClosedPipe
	}
	return len(p), nil
}

type compressionStream struct {
	state   *compressionIO
	next    func() ([]byte, bool)
	stop    func()
	cleanup runtime.Cleanup
}

func newCompressionStream(format string, decode bool) callback {
	state := &compressionIO{}
	stream := &compressionStream{state: state}
	stream.next, stream.stop = iter.Pull(func(yield func([]byte) bool) {
		state.yield = yield
		if !decode {
			state.err = runCompression(format, false, state, state)
			return
		}
		// Node's zlib binding publishes a partial output buffer only after
		// the current input succeeds. A bad checksum discards that buffer.
		state.output = bufio.NewWriterSize(state, zlibChunkSize)
		// Read can flush the output. Keep io.Copy from reserving space in
		// the same buffer across the read via bufio.Writer.ReadFrom.
		state.err = decompressTo(format, struct{ io.Writer }{state.output}, state)
		if failure, ok := errors.AsType[*httpx.FetchError](state.err); ok && failure.Code == "ERR_TRAILING_JUNK_AFTER_STREAM_END" {
			_ = state.output.Flush()
		}
	})
	// A plugin can abandon both ends without explicitly cancelling the stream.
	stream.cleanup = runtime.AddCleanup(stream, func(stop func()) { stop() }, stream.stop)
	return stream.step
}

// JS sends bytes to write, null to finish, undefined to drain output,
// or no arguments to cancel a suspended codec.
func (s *compressionStream) step(_ context.Context, a []any) (any, error) {
	defer runtime.KeepAlive(s)
	if len(a) > 0 {
		switch v := a[0].(type) {
		case []byte:
			s.state.input = v
		case nil:
			s.state.eof = true
		}
		if out, ok := s.next(); ok {
			if out == nil {
				return nil, nil
			}
			return out, nil
		}
	}
	s.cleanup.Stop()
	s.stop()
	err := s.state.err
	*s = compressionStream{}
	if len(a) == 0 || err == nil {
		return nil, nil
	}
	if failure, ok := errors.AsType[*httpx.FetchError](err); ok {
		return object("code", failure.Code, "message", failure.Message, "cause", failure.Cause), nil
	}
	code := "Z_DATA_ERROR"
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		code = "Z_BUF_ERROR"
	}
	return object("code", code, "cause", err), nil
}
