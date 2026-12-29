package dump

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/bodysource"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func captureValue(c *contracts.DumpWriteCapture) *jsonx.Object {
	response := func(r contracts.DumpWriteResponse) *jsonx.Object {
		return object("body", r.Body, "complete", r.Complete, "error", nullable(r.Error))
	}
	exchanges := jsonx.NewArray()
	for _, x := range c.Exchanges {
		req := object("url", x.URL, "method", x.Method, "headers", headerValues(x.Headers), "body", x.Body)
		ex := object("upstreamId", x.UpstreamID, "request", req, "response", nil, "error", nullable(x.Error))
		if r := x.Response; r != nil {
			res := response(r.DumpWriteResponse)
			res.Set("status", jsonx.Int(int64(r.Status)))
			res.Set("headers", headerValues(r.Headers))
			ex.Set("response", res)
		}
		exchanges.Append(ex)
	}
	result := object("exchanges", exchanges)
	if c.Response != nil {
		result.Set("response", response(*c.Response))
	}
	return result
}

type frameBuilder struct {
	ctx    context.Context
	bodies []bodysource.Replayable
}

func (b *frameBuilder) slot(body bodysource.Replayable, contentType string) (*jsonx.Object, error) {
	enc, err := ChooseBodyEncoding(func() (io.ReadCloser, error) { return body.Open(b.ctx) }, contentType)
	if err != nil {
		return nil, err
	}
	b.bodies = append(b.bodies, body)
	return object("encoding", enc, "byteLength", jsonx.Int(body.ContentLength())), nil
}

func (b *frameBuilder) message(msg *jsonx.Object, contentType string) (*jsonx.Object, error) {
	if headers, ok := msg.Array("headers"); ok {
		contentType = ContentTypeOf(headerPairs(headers))
	}
	slot, err := b.slot(msg.Field("body").(bodysource.Replayable), contentType)
	if err != nil {
		return nil, err
	}
	result := msg.ShallowCopy()
	result.Set("body", slot)
	return result, nil
}

func (b *frameBuilder) upstream(u *contracts.StoredDumpUpstreamResponse, label string) (*jsonx.Object, error) {
	body := object("type", u.Body.Type)
	switch u.Body.Type {
	case "stream":
		events, err := ValidateDumpStreamEvents(eventValues(u.Body.Events), label+" upstream response events")
		if err != nil {
			return nil, err
		}
		data, err := jsonx.Encode(events)
		if err != nil {
			return nil, err
		}
		body.Set("byteLength", jsonx.Int(int64(len(data))))
		b.bodies = append(b.bodies, httpx.BytesBody(data))
	case "bytes":
		slot, err := b.slot(httpx.BytesBody(u.Body.Bytes), ContentTypeOf(u.Headers))
		if err != nil {
			return nil, err
		}
		body.Set("body", slot)
	}
	return object("status", statusValue(u.Status), "headers", headerValues(u.Headers), "body", body), nil
}

// EncodeCaptureFrame takes a capture object whose body fields are bodysource.Replayable.
func EncodeCaptureFrame(ctx context.Context, capture *jsonx.Object, contentType string, upstream *contracts.StoredDumpUpstreamResponse, label string) (io.ReadCloser, error) {
	b := frameBuilder{ctx: ctx}
	exchanges := jsonx.NewArray()
	rows, _ := capture.Array("exchanges")
	for _, v := range rows.All() {
		x := v.(*jsonx.Object).ShallowCopy()
		for _, key := range []string{"request", "response"} {
			if m, ok := x.Object(key); ok {
				msg, err := b.message(m, "")
				if err != nil {
					return nil, err
				}
				x.Set(key, msg)
			}
		}
		exchanges.Append(x)
	}
	c := capture.ShallowCopy()
	c.Set("exchanges", exchanges)
	if r, ok := capture.Object("response"); ok {
		msg, err := b.message(r, contentType)
		if err != nil {
			return nil, err
		}
		c.Set("response", msg)
	}
	frame := object("capture", c)
	if upstream != nil {
		u, err := b.upstream(upstream, label)
		if err != nil {
			return nil, err
		}
		frame.Set("upstream", u)
	}
	header, err := marshal(frame, contracts.DumpCaptureFrameSchema)
	if err != nil {
		return nil, err
	}
	return b.frameChunks(header), nil
}

func (b *frameBuilder) frameChunks(header string) io.ReadCloser {
	ctx, cancel := context.WithCancel(b.ctx)
	return render(func(out *output) {
		out.text(header + "\n")
		for _, body := range b.bodies {
			if out.err != nil {
				return
			}
			src, err := body.Open(ctx)
			if err != nil {
				out.err = err
				return
			}
			n, err := io.Copy(out, src)
			src.Close()
			if err != nil {
				out.err = err
				return
			}
			if n != body.ContentLength() {
				out.err = fmt.Errorf("dump capture body is %d bytes but its header declares %d", n, body.ContentLength())
				return
			}
		}
	}, cancel)
}

// CaptureFrame is read once, in capture then upstream order. Cancel releases the source.
type CaptureFrame struct {
	reader            *FramedByteReader
	capture, upstream *jsonx.Object
}

func OpenCaptureFrame(stream io.ReadCloser) (*CaptureFrame, error) {
	r := NewFramedByteReader(stream)
	line, err := r.ReadLine()
	var v any
	if err == nil {
		v, err = zodx.ParseJSON(strings.TrimPrefix(string(line), "\ufeff"))
	}
	if err == nil {
		v, err = zodx.Parse(context.Background(), contracts.DumpCaptureFrameSchema, v)
	}
	if err != nil {
		r.Cancel()
		return nil, err
	}
	frame := v.(*jsonx.Object)
	capture, _ := frame.Object("capture")
	upstream, _ := frame.Object("upstream")
	return &CaptureFrame{r, capture, upstream}, nil
}

func (f *CaptureFrame) Cancel()           { f.reader.Cancel() }
func (f *CaptureFrame) HasUpstream() bool { return f.upstream != nil }

func (f *CaptureFrame) take(slot *jsonx.Object) io.Reader {
	n, _ := jsonx.ReadSafeInteger(slot.Field("byteLength"))
	return f.reader.Take(n)
}

func (f *CaptureFrame) renderSlot(o *output, msg *jsonx.Object) {
	slot, _ := msg.Object("body")
	encoding, _ := slot.String("encoding")
	o.body(encoding, f.take(slot))
}

func (o *output) head(msg *jsonx.Object) {
	if msg.Has("status") {
		o.text(`"status":`)
		o.json(msg.Field("status"))
		o.text(",")
	}
	if h, ok := msg.Array("headers"); ok {
		o.text(`"headers":`)
		o.json(headerValues(RedactSensitiveHeaders(headerPairs(h))))
		o.text(",")
	}
	o.text(`"body":`)
}

func (f *CaptureFrame) response(o *output, r *jsonx.Object) {
	if r == nil {
		o.text("null")
		return
	}
	o.text("{")
	o.head(r)
	f.renderSlot(o, r)
	o.text(`,"complete":`)
	o.json(r.Field("complete"))
	o.text(`,"error":`)
	o.json(r.Field("error"))
	o.text("}")
}

func (f *CaptureFrame) renderCapture(o *output) {
	o.text(`{"exchanges":[`)
	rows, _ := f.capture.Array("exchanges")
	for i, v := range rows.All() {
		if o.err != nil {
			return
		}
		if i > 0 {
			o.text(",")
		}
		x := v.(*jsonx.Object)
		req, _ := x.Object("request")
		res, _ := x.Object("response")
		o.text(`{"upstreamId":`)
		o.json(x.Field("upstreamId"))
		o.text(`,"request":{"url":`)
		o.json(req.Field("url"))
		o.text(`,"method":`)
		o.json(req.Field("method"))
		o.text(",")
		o.head(req)
		f.renderSlot(o, req)
		o.text(`},"response":`)
		f.response(o, res)
		o.text(`,"error":`)
		o.json(x.Field("error"))
		o.text("}")
	}
	o.text("]")
	if r, ok := f.capture.Object("response"); ok {
		o.text(`,"response":`)
		f.response(o, r)
	}
	o.text("}")
}

func (f *CaptureFrame) renderUpstream(o *output) {
	if f.upstream == nil {
		o.err = errors.New("dump capture frame has no upstream view")
		return
	}
	o.text("{")
	o.head(f.upstream)
	body, _ := f.upstream.Object("body")
	switch body.Field("type") {
	case "stream":
		o.text(`{"type":"stream","events":`)
		o.copy(f.take(body))
	case "bytes":
		o.text(`{"type":"bytes","body":`)
		f.renderSlot(o, body)
	case "none":
		o.text(`{"type":"none"`)
	}
	o.text("}}")
}

func (f *CaptureFrame) RenderCapture() io.ReadCloser  { return render(f.renderCapture, nil) }
func (f *CaptureFrame) RenderUpstream() io.ReadCloser { return render(f.renderUpstream, nil) }
