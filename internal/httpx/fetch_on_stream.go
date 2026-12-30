package httpx

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/bodysource"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const bodyWriteChunkBytes = 16384

// Request is an HTTP/1.1 request for [FetchOnStream].
type Request struct {
	Method string
	// Path is the request target, including the query.
	Path string
	// Headers are sent in order and as they are, except that Content-Length,
	// Transfer-Encoding and Connection are replaced. No Host is added.
	Headers []HeaderLine
	// Body is nil for a request without a body, as opposed to an empty one.
	Body bodysource.Replayable
}

// StreamOptions holds the optional parameters of [FetchOnStream].
type StreamOptions struct {
	// Prefix is written together with the request head.
	Prefix []byte
	// ContentDecoders extend the built-in gzip and deflate.
	ContentDecoders ContentDecoders
}

// FetchOnStream sends request over stream and returns the final response. It
// reads nothing before the request has been written completely. ctx covers the
// time until the response head has been received; the body is stopped by closing
// it. The write half of stream is left open.
func FetchOnStream(ctx context.Context, stream DuplexStream, request *Request, options StreamOptions) (*Response, error) {
	head, err := request.head()
	if err != nil {
		return nil, err
	}
	raw, err := RunAbortable(ctx, stream.CancelRead, func() (*RawResponse, error) {
		if err := request.write(ctx, stream, append(options.Prefix[:len(options.Prefix):len(options.Prefix)], head...)); err != nil {
			return nil, err
		}
		return parseResponse(stream)
	})
	if err != nil {
		return nil, err
	}
	return raw.ToResponse(options.ContentDecoders)
}

func (r *Request) head() ([]byte, error) {
	if strings.ToUpper(r.Method) == "HEAD" {
		return nil, &ProtocolError{"HEAD requests are not supported by this layer", CodeHeadRequestRejected, "RFC 9110 §6.4.1", nil}
	}
	if !isToken(r.Method) {
		return nil, &ProtocolError{"caller-supplied method is not a valid token: " + jsonx.Quote(r.Method), CodeBadHeaders, "RFC 9110 §9.1", nil}
	}
	if err := checkTarget(r.Path, "caller-supplied path"); err != nil {
		return nil, err
	}
	head := []byte(r.Method + " " + r.Path + " HTTP/1.1\r\n")
	for _, line := range r.Headers {
		if err := checkRequestField(line, "caller-supplied header"); err != nil {
			return nil, err
		}
		switch strings.ToLower(line.Name) {
		case "content-length", "transfer-encoding", "connection":
			continue
		}
		head = appendField(head, line.Name, line.Value)
	}
	head = appendField(head, "Connection", "close")
	if r.Body != nil {
		if err := checkContentLength(r.Body, "HTTP request"); err != nil {
			return nil, err
		}
		head = appendField(head, "Content-Length", strconv.FormatInt(r.Body.ContentLength(), 10))
	}
	return []byte(jsonx.ToWellFormed(string(head) + crlf)), nil
}

func checkTarget(path, what string) error {
	if path == "" {
		return &ProtocolError{what + " is empty", CodeBadHeaders, "RFC 9112 §3.2", nil}
	}
	if c, found := forbiddenTargetByte(path); found {
		return &ProtocolError{fmt.Sprintf("%s contains a forbidden byte 0x%02x", what, c), CodeBadHeaders, "RFC 9112 §3.2", nil}
	}
	return nil
}

func checkRequestField(line HeaderLine, what string) error {
	if !isToken(line.Name) {
		return &ProtocolError{what + " name is not a valid token: " + jsonx.Quote(line.Name), CodeBadHeaders, "RFC 9110 §5.6.2", nil}
	}
	if c, found := forbiddenFieldByte(line.Value); found {
		return &ProtocolError{
			fmt.Sprintf("%s value for %s contains a forbidden control byte 0x%02x", what, jsonx.Quote(line.Name), c),
			CodeBadHeaders, "RFC 9110 §5.5", nil,
		}
	}
	return nil
}

func appendField(dst []byte, name, value string) []byte {
	dst = append(dst, name...)
	dst = append(dst, ": "...)
	dst = append(dst, value...)
	return append(dst, crlf...)
}

func (r *Request) write(ctx context.Context, w io.Writer, head []byte) error {
	if _, err := w.Write(head); err != nil || r.Body == nil {
		return err
	}
	source, err := openExact(ctx, r.Body, "HTTP request")
	if err != nil {
		return err
	}
	defer source.Close()
	defer context.AfterFunc(ctx, func() { source.Close() })()
	return copyBody(w, source)
}

var uploadBuffers = sync.Pool{New: func() any { return new([bodyWriteChunkBytes + 1]byte) }}

// copyBody passes on every read of source as one write.
func copyBody(w io.Writer, source *exactReader) error {
	buf := uploadBuffers.Get().(*[bodyWriteChunkBytes + 1]byte)
	defer func() {
		clear(buf[:])
		uploadBuffers.Put(buf)
	}()
	for {
		// At the declared boundary, leave space to detect an overrun in
		// the same read before the final write completes the request.
		size := bodyWriteChunkBytes
		if source.remaining == bodyWriteChunkBytes {
			size++
		}
		n, err := source.Read(buf[:size])
		if n > 0 {
			if _, err := w.Write(buf[:n]); err != nil {
				return err
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
