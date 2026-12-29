package dump

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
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

type blobRef struct {
	key   string
	index int
}

func bodyEncoding(b contracts.DumpRequestBody, headers []contracts.DumpHeader) string {
	if b.Encoding != "" {
		return b.Encoding
	}
	tracker := newEncodingTracker(ContentTypeOf(headers))
	for len(b.Bytes) > 0 && !tracker.Invalid() {
		n := min(len(b.Bytes), streamChunkSize)
		tracker.Write(b.Bytes[:n])
		b.Bytes = b.Bytes[n:]
	}
	return tracker.Finish()
}

func (s *FileDumpStore) storeCapture(ctx context.Context, keyID, id, bucket string, record contracts.DumpWriteRecord, label string) (*jsonx.Object, []blobRef, error) {
	capture := captureValue(record.Capture)
	doc := object("capture", capture)
	type slot struct {
		msg     *jsonx.Object
		headers []contracts.DumpHeader
	}
	var slots []slot
	exchanges, _ := capture.Array("exchanges")
	for i, v := range exchanges.All() {
		x := v.(*jsonx.Object)
		req, _ := x.Object("request")
		ex := record.Capture.Exchanges[i]
		slots = append(slots, slot{req, ex.Headers})
		if res, ok := x.Object("response"); ok {
			slots = append(slots, slot{res, ex.Response.Headers})
		}
	}
	if final, ok := capture.Object("response"); ok {
		slots = append(slots, slot{final, record.Response.Headers})
	}
	if up := record.Response.Upstream; up != nil {
		body := object("type", up.Body.Type)
		if up.Body.Type == "bytes" {
			body.Set("body", up.Body.Body)
			slots = append(slots, slot{body, up.Headers})
		}
		doc.Set("upstream", object("status", statusValue(up.Status), "headers", headerValues(up.Headers), "body", body))
	}
	next := 0
	for _, slot := range slots {
		b := slot.msg.Field("body").(contracts.DumpBlobBody)
		if b.Kind == "spilled" {
			next = max(next, b.BlobIndex+1)
		}
	}
	positions := make(map[string]int)
	var blobs []blobRef
	for _, slot := range slots {
		b := slot.msg.Field("body").(contracts.DumpBlobBody)
		enc := bodyEncoding(b.DumpRequestBody, slot.headers)
		if b.Kind != "spilled" && int64(len(b.Bytes)) >= s.threshold {
			key, err := s.stageBlob(ctx, keyID, id, bucket, next)
			if err != nil {
				return nil, nil, err
			}
			src := BytesToStream(b.Bytes)
			err = s.putGzipStream(ctx, key, src)
			src.Close()
			if err != nil {
				return nil, nil, err
			}
			b.Kind, b.FileKey, b.BlobIndex = "spilled", key, next
			next++
		}
		if b.Kind == "spilled" {
			if pos, ok := positions[b.FileKey]; ok {
				blobs[pos].index = b.BlobIndex
			} else {
				positions[b.FileKey] = len(blobs)
				blobs = append(blobs, blobRef{b.FileKey, b.BlobIndex})
			}
			slot.msg.Set("body", object("fileKey", b.FileKey, "encoding", enc))
		} else {
			var data string
			if enc == "base64" {
				data = base64.StdEncoding.EncodeToString(b.Bytes)
			} else {
				if !utf8.Valid(b.Bytes) {
					return nil, nil, invalidText
				}
				data = string(b.Bytes)
			}
			slot.msg.Set("body", object("encoding", enc, "data", data))
		}
	}
	if up := record.Response.Upstream; up != nil && up.Body.Type == "stream" {
		events, err := ValidateDumpStreamEvents(eventValues(up.Body.Events), label+" upstream response events")
		if err != nil {
			return nil, nil, err
		}
		view, _ := doc.Object("upstream")
		body, _ := view.Object("body")
		body.Set("events", events)
	}
	result, err := zodx.Parse(ctx, contracts.DumpStoredCaptureSchema, doc)
	if err != nil {
		return nil, nil, fmt.Errorf("Invalid %s capture: %w", label, err)
	}
	return result.(*jsonx.Object), blobs, nil
}

type storedCapture struct {
	capture, upstream *jsonx.Object
	open              func(string) (io.ReadCloser, error)
}

func decodeCapture(data []byte, label string) (*storedCapture, error) {
	if !utf8.Valid(data) {
		return nil, invalidText
	}
	v, err := parseJSON(strings.TrimPrefix(string(data), "\ufeff"), label+" capture", contracts.DumpStoredCaptureSchema)
	if err != nil {
		return nil, err
	}
	doc := v.(*jsonx.Object)
	capture, _ := doc.Object("capture")
	upstream, _ := doc.Object("upstream")
	return &storedCapture{capture: capture, upstream: upstream}, nil
}

func (f *storedCapture) renderSlot(o *output, msg *jsonx.Object) {
	slot, _ := msg.Object("body")
	key, ref := slot.String("fileKey")
	if !ref {
		o.json(slot)
		return
	}
	encoding, _ := slot.String("encoding")
	o.openBody(func() (io.ReadCloser, error) { return f.open(key) }, "", encoding)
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

func (f *storedCapture) response(o *output, r *jsonx.Object) {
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

func (f *storedCapture) renderCapture(o *output) {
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

func (f *storedCapture) renderUpstream(o *output) {
	o.text("{")
	o.head(f.upstream)
	body, _ := f.upstream.Object("body")
	switch body.Field("type") {
	case "stream":
		o.text(`{"type":"stream","events":`)
		o.json(body.Field("events"))
	case "bytes":
		o.text(`{"type":"bytes","body":`)
		f.renderSlot(o, body)
	case "none":
		o.text(`{"type":"none"`)
	}
	o.text("}}")
}
