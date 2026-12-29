package hosts

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

func requestErrorMessage(err error) string {
	msg := strings.Join(strings.FieldsFunc(err.Error(), jsonx.IsSpace), " ")
	if jsonx.UTF16Len(msg) > 500 {
		return jsonx.Slice(msg, 0, 497) + "…"
	}
	return msg
}

func (o *inboundOffload) readRequestBody(r *http.Request, d *dump.DumpAccumulator) (common.HTTPRequestBody, error) {
	if r.Body == nil || r.Body == http.NoBody {
		return common.HTTPRequestBody{Kind: common.BodyNone}, nil
	}
	contentType := strings.Join(r.Header.Values("Content-Type"), ", ")
	if protocol.IsMultipartFormDataMediaType(contentType) {
		data, err := io.ReadAll(r.Body)
		r.Body.Close()
		var streamError *string
		if err != nil {
			data = []byte{}
			msg := requestErrorMessage(err)
			streamError = &msg
		}
		if d != nil {
			d.CaptureBuffered(contentType, data, streamError)
		}
		return parseMultipartBody(data, contentType), nil
	}
	var writer *dump.InboundWriter
	if d != nil {
		writer = d.NewInboundWriter(contentType)
	}
	return o.readJSONBody(r, writer)
}

// Keep an incomplete final rune for the next read. Invalid sequences stay
// in the prefix so utf8.Valid rejects them immediately.
func completePrefix(data []byte) int {
	start := len(data) - 1
	if data[start] >= utf8.RuneSelf {
		for start > 0 && len(data)-start < utf8.UTFMax && !utf8.RuneStart(data[start]) {
			start--
		}
		if !utf8.FullRune(data[start:]) {
			return start
		}
	}
	return len(data)
}

type textDecoder struct {
	text    strings.Builder
	pending []byte
	invalid bool
}

func (d *textDecoder) feed(chunk []byte) {
	if d.invalid || len(chunk) == 0 {
		return
	}
	if len(d.pending) > 0 {
		chunk = append(d.pending, chunk...)
	}
	end := completePrefix(chunk)
	if !utf8.Valid(chunk[:end]) {
		d.invalid = true
		d.text.Reset()
		return
	}
	d.text.Write(chunk[:end])
	d.pending = append(d.pending[:0], chunk[end:]...)
}

const readSize uint16 = 32 << 10

var jsonReadBuffers = sync.Pool{New: func() any { return new([readSize]byte) }}

func (o *inboundOffload) readJSONBody(r *http.Request, writer *dump.InboundWriter) (body common.HTTPRequestBody, err error) {
	defer r.Body.Close()
	ctx := r.Context()
	var parser *jsonx.SpillParser
	var inline textDecoder
	var total int64
	// Keep read boundaries for replay without allocating a slice per short read.
	var pending []byte
	var sizes []uint16
	var invalid bool
	defer func() {
		if err != nil {
			if parser != nil {
				parser.Abort(err)
			}
			o.discard(ctx, err)
			if writer != nil {
				writer.Fail(err, requestErrorMessage(err))
			}
		}
	}()
	var declared int64
	if o.schema != nil {
		declared = declaredContentLength(r)
	}
	undecided := o.schema != nil && declared < offloadBodyThreshold
	if o.schema != nil && !undecided {
		parser, err = o.start(ctx)
		if err != nil {
			return body, err
		}
	}
	feed := func(chunk []byte) error {
		if invalid {
			return nil
		}
		if parser == nil {
			inline.feed(chunk)
			return nil
		}
		e := parser.Feed(chunk)
		if _, ok := errors.AsType[*jsonx.StreamParseError](e); ok {
			o.discard(ctx, e)
			parser = nil
			invalid = true
			return nil
		}
		return e
	}
	buf := jsonReadBuffers.Get().(*[readSize]byte)
	defer jsonReadBuffers.Put(buf)
	for {
		n, readErr := r.Body.Read(buf[:])
		if n > 0 {
			total += int64(n)
			chunk := buf[:n]
			if writer != nil {
				writer.Write(chunk)
			}
			switch {
			case undecided && total < offloadBodyThreshold:
				// Reserve the declared size only after a full read. Tiny or empty
				// bodies should not allocate based on a large Content-Length.
				if pending == nil && n == len(buf) && declared > int64(n) {
					pending = make([]byte, 0, declared)
				}
				pending = append(pending, chunk...)
				sizes = append(sizes, uint16(n))
			default:
				if undecided {
					undecided = false
					parser, err = o.start(ctx)
					if err != nil {
						return body, err
					}
					for _, size := range sizes {
						if err = feed(pending[:size:size]); err != nil {
							return body, err
						}
						pending = pending[size:]
					}
					pending, sizes = nil, nil
				}
				if err = feed(chunk); err != nil {
					return body, err
				}
			}
		}
		if readErr == nil {
			continue
		}
		if readErr != io.EOF {
			if parser != nil {
				parser.Abort(readErr)
			}
			o.discard(ctx, readErr)
			if writer != nil {
				writer.Fail(readErr, requestErrorMessage(readErr))
			}
			return common.HTTPRequestBody{Kind: common.BodyNone}, nil
		}
		break
	}
	if writer != nil {
		writer.Finish(total)
	}
	if total == 0 {
		o.discard(ctx, nil)
		return common.HTTPRequestBody{Kind: common.BodyNone}, nil
	}
	if parser != nil {
		value, e := parser.Finish()
		if _, ok := errors.AsType[*jsonx.StreamParseError](e); ok {
			o.discard(ctx, e)
			return common.HTTPRequestBody{Kind: common.BodyInvalidJSON}, nil
		}
		if e != nil {
			return body, e
		}
		key, e := o.pack.Commit(ctx)
		if e != nil {
			return body, e
		}
		if key == "" {
			o.discard(ctx, nil)
		}
		return common.HTTPRequestBody{Kind: common.BodyJSON, Value: value}, nil
	}
	if undecided {
		return ParseHTTPRequestBody(pending, ""), nil
	}
	if invalid || inline.invalid || len(inline.pending) != 0 {
		return common.HTTPRequestBody{Kind: common.BodyInvalidJSON}, nil
	}
	return parseJSONText(inline.text.String()), nil
}

func parseJSONText(text string) common.HTTPRequestBody {
	if value, err := jsonx.Parse(jsonx.Trim(text)); err == nil {
		return common.HTTPRequestBody{Kind: common.BodyJSON, Value: value}
	}
	return common.HTTPRequestBody{Kind: common.BodyInvalidJSON}
}

func ParseHTTPRequestBody(data []byte, contentType string) common.HTTPRequestBody {
	if protocol.IsMultipartFormDataMediaType(contentType) {
		return parseMultipartBody(data, contentType)
	}
	if len(data) == 0 {
		return common.HTTPRequestBody{Kind: common.BodyNone}
	}
	if text, err := fatalUTF8(data); err == nil {
		return parseJSONText(text)
	}
	return common.HTTPRequestBody{Kind: common.BodyInvalidJSON}
}

func parseMultipartBody(data []byte, contentType string) common.HTTPRequestBody {
	if len(data) == 0 {
		return common.HTTPRequestBody{Kind: common.BodyNone}
	}
	result := ParseMultipartZeroCopy(data, contentType)
	switch result.Kind {
	case "ok":
		return common.HTTPRequestBody{Kind: common.BodyMultipart, Parts: result.Parts}
	case "fallback":
		if parts, ok := parseFormData(data, contentType); ok {
			return common.HTTPRequestBody{Kind: common.BodyMultipart, Parts: parts}
		}
	}
	return common.HTTPRequestBody{Kind: common.BodyInvalidMultipart}
}
