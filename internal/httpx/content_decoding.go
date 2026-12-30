package httpx

import (
	"bufio"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"slices"
	"strings"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// ContentDecoder undoes one content coding. Decode must not read from src
// itself, and closing its result closes src.
type ContentDecoder struct {
	Coding string // lowercase
	Decode func(src io.ReadCloser) (io.ReadCloser, error)
}

// ContentDecoders is an ordered set of decoders.
type ContentDecoders []ContentDecoder

func (d ContentDecoders) find(coding string) *ContentDecoder {
	for i := range d {
		if d[i].Coding == coding {
			return &d[i]
		}
	}
	return nil
}

var (
	// builtinDecoders are always available.
	builtinDecoders = ContentDecoders{
		{"gzip", decoderFunc(decodingReader{open: openGzip, rejectTrailing: true})},
		{"deflate", decoderFunc(decodingReader{open: openZlib, rejectTrailing: true})},
	}
	extendedDecoders = ContentDecoders{
		{"br", decoderFunc(decodingReader{open: openBrotli})},
		{"zstd", decoderFunc(decodingReader{open: openZstd})},
	}
	// fetchContentDecoders are as tolerant as the fetch function of Node.js.
	fetchContentDecoders = ContentDecoders{
		{"gzip", decoderFunc(decodingReader{open: openGzipMembers, allowTruncated: true})},
		{"x-gzip", decoderFunc(decodingReader{open: openGzipMembers, allowTruncated: true})},
		{"deflate", decoderFunc(decodingReader{open: openDeflate, allowTruncated: true})},
		{"br", decoderFunc(decodingReader{open: openBrotli, allowTruncated: true})},
		{"zstd", decoderFunc(decodingReader{open: openZstdPrefix})},
	}
)

// ExtendedContentDecoders returns the decoders for br and zstd, which
// [FetchOnStream] supports only if they are passed to it.
func ExtendedContentDecoders() ContentDecoders { return slices.Clone(extendedDecoders) }

// decodeContent undoes the codings listed in headers and removes the fields
// that describe the encoded form.
func decodeContent(body io.ReadCloser, headers *Headers, decoders ContentDecoders) (io.ReadCloser, error) {
	value, ok := headers.Get("content-encoding")
	if !ok {
		return body, nil
	}
	var chain []*ContentDecoder
	for _, coding := range slices.Backward(strings.Split(strings.ToLower(value), ",")) {
		if coding = jsonx.Trim(coding); coding == "identity" {
			continue
		}
		decoder := decoders.find(coding)
		if decoder == nil {
			decoder = builtinDecoders.find(coding)
		}
		if decoder == nil {
			err := unsupportedCoding(coding, decoders)
			cancelBody(body, err)
			return nil, err
		}
		chain = append(chain, decoder)
	}
	if len(chain) == 0 {
		return body, nil
	}
	for _, decoder := range chain {
		decoded, err := decoder.Decode(body)
		if err != nil {
			cancelBody(body, err)
			return nil, err
		}
		body = decoded
	}
	headers.Delete("content-encoding")
	headers.Delete("content-length")
	return body, nil
}

// cancelBody gives up body with reason, as canceling a stream does.
func cancelBody(body io.ReadCloser, reason error) {
	if canceller, ok := body.(interface{ cancel(error) bool }); ok {
		canceller.cancel(reason)
		return
	}
	body.Close()
}

func unsupportedCoding(coding string, decoders ContentDecoders) error {
	var supported []string
	for _, decoder := range slices.Concat(builtinDecoders, decoders) {
		if !slices.Contains(supported, decoder.Coding) {
			supported = append(supported, decoder.Coding)
		}
	}
	return &ProtocolError{
		Message: "socket transport cannot decode upstream Content-Encoding " + jsonx.Quote(coding) +
			"; supported codings are " + strings.Join(supported, ", "),
		Code: CodeUnsupportedContentEncoding,
	}
}

// NewGzipReader decompresses a single gzip member, incrementally and with the
// error behavior of a DecompressionStream: truncation, corruption and anything
// after the member are errors, while errors of src pass through unchanged.
// Closing the result closes src.
func NewGzipReader(src io.ReadCloser) io.ReadCloser {
	return &decodingReader{src: src, open: openGzip, rejectTrailing: true}
}

// CopyGzip streams a single member into a decoder's output buffer. The
// caller publishes full chunks and discards the pending chunk on failure.
func CopyGzip(dst io.Writer, src io.Reader, buf []byte) error {
	r := &decodingReader{src: io.NopCloser(src), rejectTrailing: true, open: func(input *bufio.Reader) (io.Reader, error) {
		g := &gzipReader{deferTrailer: true}
		return g, g.Reset(input)
	}}
	_, err := io.CopyBuffer(dst, r, buf)
	return err
}

type openFunc func(src *bufio.Reader) (io.Reader, error)

// decoderFunc returns a function that makes copies of template.
func decoderFunc(template decodingReader) func(io.ReadCloser) (io.ReadCloser, error) {
	return func(src io.ReadCloser) (io.ReadCloser, error) {
		d := template
		d.src = src
		return &d, nil
	}
}

// zlibError is a decompressor failure as Node.js reports it, with the zlib
// code and message.
type zlibError struct {
	code    string
	message string
}

func (e *zlibError) Error() string { return e.message }

// gzipReader decodes one gzip member with the error behavior of zlib, which
// backs JavaScript's DecompressionStream.
type gzipReader struct {
	src          *bufio.Reader
	decompressor io.ReadCloser
	digest       uint32
	size         uint32
	deferTrailer bool
}

func newGzipReader(src *bufio.Reader) (*gzipReader, error) {
	r := &gzipReader{}
	if err := r.Reset(src); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *gzipReader) Reset(src *bufio.Reader) error {
	r.src = src
	r.digest, r.size = 0, 0
	if err := r.readHeader(); err != nil {
		return err
	}
	if r.decompressor == nil {
		r.decompressor = flate.NewReader(src)
	} else {
		r.decompressor.(flate.Resetter).Reset(src, nil)
	}
	return nil
}

func (r *gzipReader) readHeader() error {
	var crc uint32
	var buf [10]byte
	read := func(p []byte) error {
		if _, err := io.ReadFull(r.src, p); err != nil {
			return err
		}
		crc = crc32.Update(crc, crc32.IEEETable, p)
		return nil
	}
	readByte := func() (byte, error) {
		b, err := r.src.ReadByte()
		if err != nil {
			return 0, unexpectedEOF(err)
		}
		var one [1]byte
		one[0] = b
		crc = crc32.Update(crc, crc32.IEEETable, one[:])
		return b, nil
	}
	if err := read(buf[:2]); err != nil {
		return err
	}
	if buf[0] != 0x1f || buf[1] != 0x8b {
		return &zlibError{"Z_DATA_ERROR", "incorrect header check"}
	}
	if err := read(buf[2:3]); err != nil {
		return err
	}
	if buf[2] != 8 {
		return &zlibError{"Z_DATA_ERROR", "unknown compression method"}
	}
	if err := read(buf[3:4]); err != nil {
		return err
	}
	flags := buf[3]
	if flags&0xe0 != 0 {
		return &zlibError{"Z_DATA_ERROR", "unknown header flags set"}
	}
	if err := read(buf[4:10]); err != nil {
		return err
	}
	if flags&0x04 != 0 {
		var extra [2]byte
		if err := read(extra[:]); err != nil {
			return unexpectedEOF(err)
		}
		for length := int(binary.LittleEndian.Uint16(extra[:])); length > 0; {
			n := min(length, len(buf))
			if err := read(buf[:n]); err != nil {
				return unexpectedEOF(err)
			}
			length -= n
		}
	}
	if flags&0x18 != 0 {
		for _, flag := range []byte{0x08, 0x10} {
			if flags&flag == 0 {
				continue
			}
			for {
				b, err := readByte()
				if err != nil {
					return err
				}
				if b == 0 {
					break
				}
			}
		}
	}
	if flags&0x02 != 0 {
		var check [2]byte
		if _, err := io.ReadFull(r.src, check[:]); err != nil {
			return unexpectedEOF(err)
		}
		if binary.LittleEndian.Uint16(check[:]) != uint16(crc) {
			return &zlibError{"Z_DATA_ERROR", "header crc mismatch"}
		}
	}
	return nil
}

func (r *gzipReader) Read(p []byte) (int, error) {
	n, err := r.decompressor.Read(p)
	r.digest = crc32.Update(r.digest, crc32.IEEETable, p[:n])
	r.size += uint32(n)
	if err != io.EOF {
		return n, err
	}
	// Check all available trailer fields before publishing the final bytes.
	// A split trailer must not block the consumer waiting for those bytes.
	if n > 0 && (r.deferTrailer || r.src.Buffered() < 4) {
		return n, nil
	}
	crc, err := r.src.Peek(4)
	if err != nil {
		return 0, unexpectedEOF(err)
	}
	if binary.LittleEndian.Uint32(crc) != r.digest {
		return 0, &zlibError{"Z_DATA_ERROR", "incorrect data check"}
	}
	if n > 0 && r.src.Buffered() < 8 {
		return n, nil
	}
	trailer, err := r.src.Peek(8)
	if err != nil {
		return 0, unexpectedEOF(err)
	}
	if binary.LittleEndian.Uint32(trailer[4:]) != r.size {
		return 0, &zlibError{"Z_DATA_ERROR", "incorrect length check"}
	}
	// Signal EOF on the next read so gzipMembers does not wait for
	// another header before delivering the current member.
	if n > 0 {
		return n, nil
	}
	r.src.Discard(8)
	return 0, io.EOF
}

func openGzip(src *bufio.Reader) (io.Reader, error) { return newGzipReader(src) }

// openGzipMembers decodes any number of members, optionally followed by zeros.
func openGzipMembers(src *bufio.Reader) (io.Reader, error) {
	if err := checkGzipMagic(src); err != nil {
		return nil, err
	}
	r, err := openGzip(src)
	if err != nil {
		return nil, err
	}
	return &gzipMembers{src, r.(*gzipReader)}, nil
}

type gzipMembers struct {
	src    *bufio.Reader
	member *gzipReader
}

func (r *gzipMembers) Read(p []byte) (int, error) {
	n, err := r.member.Read(p)
	if err != io.EOF {
		return n, err
	}
	if next, err := r.src.Peek(1); err != nil || next[0] == 0 {
		return n, io.EOF
	}
	if err := checkGzipMagic(r.src); err != nil {
		return n, err
	}
	if err := r.member.Reset(r.src); err != nil {
		return n, unexpectedEOF(err)
	}
	return n, nil
}

// checkGzipMagic recognizes foreign data that is shorter than a gzip header,
// which would otherwise pass for a truncated one.
func checkGzipMagic(src *bufio.Reader) error {
	first, err := src.Peek(1)
	if err != nil {
		return err
	}
	if first[0] != 0x1F {
		return gzip.ErrHeader
	}
	return nil
}

func unexpectedEOF(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

// openDeflate also accepts data without the zlib format around it.
func openDeflate(src *bufio.Reader) (io.Reader, error) {
	first, err := src.Peek(1)
	if err != nil {
		return nil, err
	}
	if first[0]&0x0F == 8 {
		return openZlib(src)
	}
	return flate.NewReader(src), nil
}

func openZlib(src *bufio.Reader) (io.Reader, error) { return zlib.NewReader(src) }

func openBrotli(src *bufio.Reader) (io.Reader, error) {
	return brotliReader{brotli.NewReader(src)}, nil
}

// brotliReader ends at the end of the stream even if more input follows.
type brotliReader struct{ *brotli.Reader }

func (r brotliReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	// The package does not export this error, which it only returns after the
	// complete stream has been decoded.
	if err != nil && err.Error() == "brotli: excessive input" {
		err = io.EOF
	}
	return n, err
}

func openZstd(src *bufio.Reader) (io.Reader, error) {
	// The library takes an empty input for zero frames.
	if _, err := src.Peek(1); err != nil {
		return nil, err
	}
	// With a concurrency of 1 the decoder has no goroutines, so that it can be
	// left to the garbage collector. 128 MiB is the window limit of libzstd.
	return zstd.NewReader(src, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(128<<20))
}

// openZstdPrefix ignores what follows the frames.
func openZstdPrefix(src *bufio.Reader) (io.Reader, error) {
	r, err := openZstd(src)
	return &zstdPrefix{r: r}, err
}

type zstdPrefix struct {
	r       io.Reader
	started bool
}

func (r *zstdPrefix) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	r.started = r.started || n > 0
	if r.started && errors.Is(err, zstd.ErrMagicMismatch) {
		err = io.EOF
	}
	return n, err
}

// decodingReader runs a decompressor over src.
type decodingReader struct {
	src            io.ReadCloser
	open           openFunc
	rejectTrailing bool // report data after the compressed stream
	allowTruncated bool // take the end of src for the end of the stream

	input   *bufio.Reader
	decoder io.Reader
	srcErr  error // of src, other than io.EOF
	ended   bool  // the decoder has reached the end of its stream
	err     error
}

// sourceReader notes errors of src, which decompressors may replace.
type sourceReader struct{ d *decodingReader }

func (s sourceReader) Read(p []byte) (int, error) {
	n, err := s.d.src.Read(p)
	if err != nil && err != io.EOF {
		s.d.srcErr = err
	}
	return n, err
}

func (d *decodingReader) Read(p []byte) (int, error) {
	if len(p) == 0 || d.err != nil {
		return 0, d.err
	}
	n, err := d.decode(p)
	switch {
	case err == nil:
		return n, nil
	case d.srcErr != nil:
		d.err = d.srcErr
	case err == io.EOF:
		d.err = io.EOF
	default:
		d.err = decodingError(err)
	}
	if d.err != io.EOF {
		d.src.Close()
	}
	return n, d.err
}

func (d *decodingReader) decode(p []byte) (int, error) {
	if d.decoder == nil {
		d.input = bufio.NewReaderSize(sourceReader{d}, readBufferBytes/2)
		decoder, err := d.open(d.input)
		if err != nil {
			return 0, d.truncation(unexpectedEOF(err))
		}
		d.decoder = decoder
	}
	for !d.ended {
		n, err := d.decoder.Read(p)
		if err != io.EOF {
			if n > 0 || err != nil {
				return n, d.truncation(err)
			}
			continue
		}
		d.ended = true
		if n > 0 {
			return n, nil
		}
	}
	// Reading src to its end also reports broken message framing.
	if d.rejectTrailing {
		if _, err := d.input.ReadByte(); err != nil {
			return 0, err
		}
		return 0, errTrailingJunk
	}
	if _, err := io.Copy(io.Discard, d.input); err != nil {
		return 0, err
	}
	return 0, io.EOF
}

func (d *decodingReader) truncation(err error) error {
	if d.allowTruncated && d.srcErr == nil && errors.Is(err, io.ErrUnexpectedEOF) {
		return io.EOF
	}
	return err
}

func (d *decodingReader) Close() error { return d.src.Close() }

var errTrailingJunk = &FetchError{
	Message: "Trailing junk found after the end of the compressed stream",
	Code:    "ERR_TRAILING_JUNK_AFTER_STREAM_END",
}

func decodingError(err error) error {
	if err == errTrailingJunk {
		return err
	}
	if errors.Is(err, zstd.ErrMagicMismatch) {
		return errors.New("Unknown frame descriptor")
	}
	if zerr, ok := errors.AsType[*zlibError](err); ok {
		return zlibFailure(zerr.code, zerr.message)
	}
	switch {
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return zlibFailure("Z_BUF_ERROR", "unexpected end of file")
	case errors.Is(err, zlib.ErrChecksum), errors.Is(err, gzip.ErrChecksum):
		return zlibFailure("Z_DATA_ERROR", "incorrect data check")
	case errors.Is(err, zlib.ErrHeader), errors.Is(err, gzip.ErrHeader):
		return zlibFailure("Z_DATA_ERROR", "incorrect header check")
	}
	var corrupt flate.CorruptInputError
	if errors.As(err, &corrupt) {
		return zlibFailure("Z_DATA_ERROR", err.Error())
	}
	return &FetchError{Cause: err}
}

func zlibFailure(code, message string) error {
	return &FetchError{
		Code:  code,
		Cause: &SystemError{Name: "Error", Message: message, Code: code},
	}
}
