package server

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"sync"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

const brotliDynamicQuality = 4

var NodeHTTPContentEncoders = []platform.ContentEncoder{
	{Coding: "zstd", Encode: compressZstd},
	{Coding: "br", Encode: compressBrotli},
}

var NodeHTTPContentDecoders = httpx.ContentDecoders{
	{Coding: "br", Decode: func(src io.ReadCloser) (io.ReadCloser, error) {
		d := newCodingReader(src)
		d.decoder = brotli.NewReader(&d.source)
		return d, nil
	}},
	{Coding: "zstd", Decode: func(src io.ReadCloser) (io.ReadCloser, error) {
		d := newCodingReader(src)
		frames := &zstdFrames{src: bufio.NewReaderSize(&d.source, 32<<10)}
		decoder, err := zstd.NewReader(frames, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(128<<20))
		if err != nil {
			return nil, err
		}
		d.decoder = decoder
		return d, nil
	}},
}

func compressBrotli(data []byte) []byte {
	var buf bytes.Buffer
	w := brotli.NewWriterLevel(&buf, brotliDynamicQuality)
	if _, err := w.Write(data); err != nil {
		panic(err)
	}
	if err := w.Close(); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

const dynamicZstdWindow = 2 << 20

func zstdEncoder(single bool) func() *zstd.Encoder {
	return sync.OnceValue(func() *zstd.Encoder {
		w, err := zstd.NewWriter(nil,
			zstd.WithEncoderCRC(false),
			zstd.WithZeroFrames(true),
			zstd.WithWindowSize(dynamicZstdWindow),
			zstd.WithSingleSegment(single),
			zstd.WithAllLitEntropyCompression(true),
		)
		if err != nil {
			panic(err)
		}
		return w
	})
}

var (
	singleZstd   = zstdEncoder(true)
	windowedZstd = zstdEncoder(false)
)

func compressZstd(data []byte) []byte {
	if len(data) <= dynamicZstdWindow {
		return singleZstd().EncodeAll(data, nil)
	}
	return windowedZstd().EncodeAll(data, nil)
}

type codingSource struct {
	io.Reader
	err error
}

func (s *codingSource) Read(p []byte) (int, error) {
	if s.err != nil {
		return 0, s.err
	}
	n, err := s.Reader.Read(p)
	s.err = err
	return n, err
}

type codingReader struct {
	source      codingSource
	closeSource func() error
	mu          sync.Mutex
	decoder     io.Reader
	terminal    error
}

func newCodingReader(src io.ReadCloser) *codingReader {
	return &codingReader{source: codingSource{Reader: src}, closeSource: sync.OnceValue(src.Close)}
}

func (d *codingReader) finish(err error) {
	if z, ok := d.decoder.(*zstd.Decoder); ok {
		z.Close()
	}
	d.decoder = nil
	d.terminal = err
}

func (d *codingReader) Close() error {
	err := d.closeSource()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.finish(io.EOF)
	return err
}

func (d *codingReader) Read(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(p) == 0 || d.terminal != nil {
		return 0, d.terminal
	}
	for {
		n, err := d.decoder.Read(p)
		if err == nil {
			if n > 0 {
				return n, nil
			}
			continue
		}
		switch {
		case d.source.err != nil && d.source.err != io.EOF:
			err = d.source.err
		case err == io.EOF:
		case err == io.ErrUnexpectedEOF || err == errZstdHeader:
			err = &httpx.SystemError{Name: "TypeError", Code: "Z_BUF_ERROR"}
		default:
			if _, ok := d.decoder.(*zstd.Decoder); ok {
				err = zstdError(err)
			} else if err.Error() == "brotli: excessive input" {
				err = io.EOF
			} else {
				err = &httpx.SystemError{Name: "TypeError", Code: "ERR__ERROR_FORMAT_" + strings.TrimPrefix(err.Error(), "brotli: ")}
			}
		}
		if err != io.EOF {
			_ = d.closeSource()
		}
		d.finish(err)
		return n, err
	}
}

func zstdError(err error) error {
	code, message := "corruption_detected", "Data corruption detected"
	switch err {
	case zstd.ErrMagicMismatch:
		code, message = "prefix_unknown", "Unknown frame descriptor"
	case zstd.ErrWindowSizeExceeded, zstd.ErrDecoderSizeExceeded:
		code, message = "frameParameter_windowTooLarge", "Frame requires too much memory for decoding"
	case zstd.ErrUnknownDictionary:
		code, message = "dictionary_wrong", "Dictionary mismatch"
	case zstd.ErrCRCMismatch:
		code, message = "checksum_wrong", "Restored data doesn't match checksum"
	default:
		if err.Error() == "reserved bit set on frame header" {
			code, message = "frameParameter_unsupported", "Unsupported frame parameter"
		}
	}
	return &httpx.SystemError{Name: "Error", Code: "ZSTD_error_" + code, Message: message}
}

// The decoder treats io.ErrUnexpectedEOF at the start of a frame as clean EOF.
var errZstdHeader = errors.New("truncated zstd frame header")

// zstdFrames exposes consecutive frames up to the first non-frame suffix.
// The decoder buffers whole blocks, so split raw blocks at input boundaries
// to deliver their available prefix even if the source ends mid-block.
type zstdFrames struct {
	src                     *bufio.Reader
	remaining               int64
	header                  []byte
	blockHeader             [4]byte
	raw                     int
	last, checksum, started bool
}

func (f *zstdFrames) Read(p []byte) (int, error) {
	for len(f.header) == 0 && f.remaining == 0 {
		if err := f.next(); err != nil {
			return 0, err
		}
	}
	if len(f.header) > 0 {
		n := copy(p, f.header)
		f.header = f.header[n:]
		return n, nil
	}
	n, err := f.src.Read(p[:min(int64(len(p)), f.remaining)])
	f.remaining -= int64(n)
	if err == io.EOF && f.remaining > 0 {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

func (f *zstdFrames) next() error {
	if f.raw > 0 {
		return f.rawBlock()
	}
	if !f.started || f.last {
		return f.frame()
	}
	b, err := f.src.Peek(3)
	if err != nil {
		return io.ErrUnexpectedEOF
	}
	block := uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16
	f.last = block&1 != 0
	size := int(block >> 3)
	switch (block >> 1) & 3 {
	case 0:
		if size > 0 && size <= 128<<10 {
			_, _ = f.src.Discard(3)
			f.raw = size
			return f.rawBlock()
		}
	case 1:
		size = 1
	}
	f.remaining = int64(3 + size)
	if f.last && f.checksum {
		f.remaining += 4
	}
	return nil
}

func (f *zstdFrames) rawBlock() error {
	if _, err := f.src.Peek(1); err != nil {
		return io.ErrUnexpectedEOF
	}
	n := min(f.raw, f.src.Buffered())
	f.raw -= n
	f.remaining = int64(n)
	block := uint32(n) << 3
	if f.raw == 0 && f.last {
		block |= 1
		if f.checksum {
			f.remaining += 4
		}
	}
	binary.LittleEndian.PutUint32(f.blockHeader[:], block)
	f.header = f.blockHeader[:3]
	return nil
}

func (f *zstdFrames) frame() error {
	if f.started {
		const magic = "\x28\xb5\x2f\xfd"
		for i := range len(magic) {
			b, err := f.src.Peek(i + 1)
			if err != nil || b[i] != magic[i] {
				return io.EOF
			}
		}
	}
	var h zstd.Header
	for size := 4; ; size++ {
		b, err := f.src.Peek(size)
		if err != nil {
			return errZstdHeader
		}
		if err := h.Decode(b); err != nil {
			if err == io.ErrUnexpectedEOF {
				continue
			}
			return err
		}
		f.started, f.last, f.checksum = true, h.Skippable, h.HasCheckSum
		f.remaining = int64(h.HeaderSize) + int64(h.SkippableSize)
		return nil
	}
}
