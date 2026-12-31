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

var inboundReadBuffers = sync.Pool{New: func() any { return new([readSize]byte) }}

func (o *inboundOffload) readRequestBody(r *http.Request, d *dump.DumpAccumulator) (body common.HTTPRequestBody, err error) {
	return o.readLimitedBody(r, d, nil)
}

func (o *inboundOffload) readLimitedBody(r *http.Request, d *dump.DumpAccumulator, limit *int64) (body common.HTTPRequestBody, err error) {
	none := common.HTTPRequestBody{Kind: common.BodyNone}
	if r.Body == nil || r.Body == http.NoBody {
		return none, nil
	}
	defer r.Body.Close()
	ctx := r.Context()
	contentType := strings.Join(r.Header.Values("Content-Type"), ", ")
	var writer *dump.InboundWriter
	if d != nil {
		writer = d.BeginRequestBody(contentType)
	}
	var mp *multipartParser
	var parser *jsonx.SpillParser
	var inline textDecoder
	var total int64
	var pending []byte
	var sizes []uint16
	invalidKind := common.BodyInvalidJSON
	invalid := false
	if protocol.IsMultipartFormDataMediaType(contentType) {
		invalidKind = common.BodyInvalidMultipart
		var boundaryErr error
		mp, boundaryErr = newMultipartParser(ctx, contentType)
		invalid = boundaryErr != nil
	}
	abort := func(reason error) {
		if mp != nil {
			mp.Abort(reason)
		}
		if parser != nil {
			parser.Abort(reason)
		}
		o.discard(ctx, reason)
	}
	fail := func(reason error) {
		abort(reason)
		if writer != nil {
			writer.Fail(reason)
		}
	}
	defer func() {
		if err != nil {
			fail(err)
		}
	}()
	start := func() error {
		if mp != nil {
			enabled, e := o.enabled(ctx)
			if e != nil || !enabled {
				return e
			}
			mp.offload = o
			return o.startPack(ctx)
		}
		var e error
		parser, e = o.start(ctx)
		return e
	}
	var declared int64
	undecided := !invalid && (mp != nil || o.schema != nil)
	if undecided {
		declared = declaredContentLength(r)
		if declared >= offloadBodyThreshold {
			undecided = false
			if err = start(); err != nil {
				return body, err
			}
		}
	}
	check := func(e error) error {
		if e == nil {
			return nil
		}
		_, badJSON := errors.AsType[*jsonx.StreamParseError](e)
		_, badMultipart := errors.AsType[*MultipartParseError](e)
		if mp != nil && badMultipart || parser != nil && badJSON {
			abort(e)
			invalid = true
			return nil
		}
		return e
	}
	feed := func(chunk []byte) error {
		switch {
		case invalid:
			return nil
		case mp != nil:
			return check(mp.Feed(chunk))
		case parser != nil:
			return check(parser.Feed(chunk))
		default:
			inline.feed(chunk)
			return nil
		}
	}
	buf := inboundReadBuffers.Get().(*[readSize]byte)
	defer inboundReadBuffers.Put(buf)
	for {
		n, readErr := r.Body.Read(buf[:])
		if n > 0 {
			total += int64(n)
			if limit != nil && total > *limit {
				return none, errBodyLimit
			}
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
					err = start()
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
			if failure, ok := readErr.(streamFailure); ok {
				return none, failure.error
			}
			fail(readErr)
			return none, nil
		}
		break
	}
	if writer != nil {
		writer.Finish()
		writer = nil
	}
	if total == 0 {
		abort(nil)
		return none, nil
	}
	if undecided && mp == nil {
		return ParseHTTPRequestBody(pending, contentType), nil
	}
	if undecided {
		mp.eager = true
		if err = feed(pending); err != nil {
			return body, err
		}
	}
	if !invalid {
		switch {
		case mp != nil:
			body.Kind = common.BodyMultipart
			body.Parts, err = mp.Finish()
		case parser != nil:
			body.Kind = common.BodyJSON
			body.Value, err = parser.Finish()
		default:
			if inline.invalid || len(inline.pending) != 0 {
				return common.HTTPRequestBody{Kind: common.BodyInvalidJSON}, nil
			}
			return parseJSONText(inline.text.String()), nil
		}
		if err = check(err); err != nil {
			return body, err
		}
	}
	if invalid {
		return common.HTTPRequestBody{Kind: invalidKind}, nil
	}
	if o.pack != nil {
		key, e := o.pack.Commit(ctx)
		if e != nil {
			return body, e
		}
		if key == "" {
			o.discard(ctx, nil)
		}
	}
	return body, nil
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
	if parts := ParseMultipartBytes(data, contentType); parts != nil {
		return common.HTTPRequestBody{Kind: common.BodyMultipart, Parts: parts}
	}
	return common.HTTPRequestBody{Kind: common.BodyInvalidMultipart}
}
