package httpx

import (
	"bytes"
	"context"
	"io"

	"github.com/XiaoMengXinX/Floway-Go/internal/bodysource"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// maxSafeInteger is JavaScript's Number.MAX_SAFE_INTEGER, the largest accepted
// content length.
const maxSafeInteger = 1<<53 - 1

// BytesBody is a request body held in memory.
type BytesBody []byte

func (b BytesBody) ContentLength() int64 { return int64(len(b)) }

func (b BytesBody) Open(context.Context) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(b)), nil
}

// TextBody is a string request body. [Client.Fetch] labels it text/plain unless
// the caller sets a content type.
type TextBody string

func (b TextBody) ContentLength() int64 { return int64(len(b)) }

func (b TextBody) Open(ctx context.Context) (io.ReadCloser, error) {
	return BytesBody(jsonx.ToWellFormed(string(b))).Open(ctx)
}

// FormBody is an encoded multipart or urlencoded form with the content type to
// send unless the caller sets one.
type FormBody struct {
	BytesBody
	ContentType string
}

// ReadReplayableBody returns the content of body.
func ReadReplayableBody(ctx context.Context, body bodysource.Replayable) ([]byte, error) {
	if err := checkContentLength(body, "Replayable"); err != nil {
		return nil, err
	}
	source, err := openExact(ctx, body, "Replayable")
	if err != nil {
		return nil, err
	}
	defer source.Close()
	data, err := io.ReadAll(source)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func checkContentLength(body bodysource.Replayable, label string) error {
	if length := body.ContentLength(); length < 0 || length > maxSafeInteger {
		return jsonx.RangeErrorf("%s body content length must be a non-negative safe integer", label)
	}
	return nil
}

// exactReader fails unless its source yields exactly the declared number of
// bytes.
type exactReader struct {
	io.ReadCloser
	remaining int64
	label     string
	eof       bool
	mismatch  error // distinguish a length mismatch from a simultaneous write failure
}

func openExact(ctx context.Context, body bodysource.Replayable, label string) (*exactReader, error) {
	source, err := body.Open(ctx)
	if err != nil {
		return nil, err
	}
	return &exactReader{ReadCloser: source, remaining: body.ContentLength(), label: label}, nil
}

func (r *exactReader) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	r.eof = err == io.EOF
	r.remaining -= int64(n)
	if r.remaining < 0 {
		r.mismatch = jsonx.RangeErrorf("%s body stream exceeded its declared content length", r.label)
		return 0, r.mismatch
	}
	if err == io.EOF && r.remaining > 0 {
		r.mismatch = jsonx.RangeErrorf("%s body stream ended before its declared content length", r.label)
		return n, r.mismatch
	}
	return n, err
}
