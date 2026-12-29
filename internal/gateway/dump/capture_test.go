package dump

import (
	"bytes"
	"errors"
	"io"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/bodysource"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type declaredBody struct {
	httpx.BytesBody
	length int64
}

func (b declaredBody) ContentLength() int64 { return b.length }

func eachMessage(capture *jsonx.Object, visit func(*jsonx.Object)) {
	for _, v := range arr(capture, "exchanges").All() {
		x := v.(*jsonx.Object)
		visit(obj(x, "request"))
		if res := obj(x, "response"); res != nil {
			visit(res)
		}
	}
	if res := obj(capture, "response"); res != nil {
		visit(res)
	}
}

func responseFrom(o *jsonx.Object) *contracts.StoredDumpUpstreamResponse {
	if o == nil {
		return nil
	}
	b := obj(o, "body")
	body := contracts.StoredDumpResponseBody{Type: str(b, "type")}
	body.Bytes, _ = b.Field("body").([]byte)
	for _, e := range arr(b, "events").All() {
		body.Events = append(body.Events, e.(*jsonx.Object))
	}
	return &contracts.StoredDumpUpstreamResponse{Status: ptrStatus(o.Field("status")), Headers: headerPairs(arr(o, "headers")), Body: body}
}

func frameVector(c *testvec.Case) {
	var data []byte
	if str(c.Raw, "symbol") == "openCaptureFrame" {
		data = c.Arg(0).([]byte)
	} else {
		capture := c.Arg(0).(*jsonx.Object)
		eachMessage(capture, func(msg *jsonx.Object) {
			body := httpx.BytesBody(msg.Field("body").([]byte))
			if n, ok := msg.Get("declared"); ok {
				msg.Set("body", declaredBody{body, num(n)})
				msg.Delete("declared")
			} else {
				msg.Set("body", body)
			}
		})
		upstream, _ := c.Arg(2).(*jsonx.Object)
		src, err := EncodeCaptureFrame(c.Context(), capture, c.Arg(1).(string), responseFrom(upstream), c.Arg(3).(string))
		if err == nil {
			data, err = ReadStreamBytes(src)
		}
		if err != nil {
			c.CheckError(err)
			return
		}
		header, bodies, found := bytes.Cut(data, []byte{'\n'})
		if !found {
			c.Fatal("missing header")
		}
		result := obj(c.Raw, "result")
		c.Diff("header", obj(result, "header").Field("$json"), string(header))
		c.Diff("bodies", result.Field("bodies"), bodies)
		data = data[:int64(len(data))-num(c.Raw.Field("truncateBytes"))]
	}
	frame, err := OpenCaptureFrame(BytesToStream(data))
	c.CheckError(err)
	if err != nil {
		return
	}
	defer frame.Cancel()
	opened := obj(c.Raw, "opened")
	c.Diff("hasUpstream", opened.Field("hasUpstream"), frame.HasUpstream())
	for _, entry := range arr(opened, "render").All() {
		pair := entry.(*jsonx.Array)
		var src io.ReadCloser
		if pair.At(0) == "capture" {
			src = frame.RenderCapture()
		} else {
			src = frame.RenderUpstream()
		}
		output, err := ReadStreamBytes(src)
		var got any = string(output)
		if err != nil {
			got = err
		}
		c.Diff(pair.At(0).(string), pair.At(1), got)
	}
}

func expandCapture(c *testvec.Case, capture *contracts.DumpWriteCapture) *jsonx.Object {
	result := captureValue(capture)
	eachMessage(result, func(msg *jsonx.Object) {
		body := msg.Field("body").(bodysource.Replayable)
		data, err := httpx.ReadReplayableBody(c.Context(), body)
		must(c, err)
		msg.Set("body", object("byteLength", jsonx.Int(body.ContentLength()), "bytes", data))
	})
	for _, v := range arr(result, "exchanges").All() {
		x := v.(*jsonx.Object)
		if res := obj(x, "response"); res != nil {
			x.Set("response", object("status", res.Field("status"), "headers", res.Field("headers"), "body", res.Field("body"), "complete", res.Field("complete"), "error", res.Field("error")))
		}
		for _, msg := range []*jsonx.Object{x, obj(x, "response")} {
			if line, _, ok := strings.Cut(str(msg, "error"), "\ngoroutine "); ok {
				msg.Set("error", "<stack>"+line)
			}
		}
	}
	return result
}

func pipelineHeaders(a *jsonx.Array) pipeline.Headers {
	var h pipeline.Headers
	for _, v := range a.All() {
		pair := v.(*jsonx.Array)
		name := pair.At(0).(string)
		if secret, ok := pair.At(1).(pipeline.Secret[string]); ok {
			h = append(h, pipeline.Hidden(name, secret))
		} else {
			h = append(h, pipeline.Plain(name, pair.At(1).(string)))
		}
	}
	return h
}

func reasonValue(v any) any {
	if o, ok := v.(*jsonx.Object); ok && o.Has("error") {
		return errors.New(str(o, "error"))
	}
	return v
}

func httpVector(c *testvec.Case) {
	session := CreateHTTPCapture()
	var recorders []*Recorder
	for _, v := range c.Arg(0).(*jsonx.Array).All() {
		req := v.(*jsonx.Object)
		id := str(req, "upstreamId")
		if id == "" {
			id = "u"
		}
		body, _ := req.Field("body").([]byte)
		var stream io.ReadCloser
		if a, ok := req.Array("stream"); ok {
			stream = IterableToStream(func(yield func([]byte, error) bool) {
				for _, chunk := range a.All() {
					if err, ok := reasonValue(chunk).(error); ok {
						yield(nil, err)
						return
					}
					if !yield(chunk.([]byte), nil) {
						return
					}
				}
			})
		}
		r := session.CaptureRequest(core.CaptureRequest{UpstreamID: id, Method: "POST", URL: "https://u.test/", Headers: pipelineHeaders(arr(req, "headers")), Bytes: body}, stream)
		recorders = append(recorders, r)
	}
	for _, op := range c.Arg(1).(*jsonx.Array).All() {
		a := op.(*jsonx.Array)
		r := recorders[num(a.At(0))]
		switch a.At(1) {
		case "recordResponse":
			h := a.At(2).(*jsonx.Object)
			r.RecordResponse(core.ResponseHead{Status: int(num(h.Field("status"))), Headers: pipelineHeaders(arr(h, "headers"))})
		case "recordChunk":
			data := a.At(2).([]byte)
			r.RecordChunk(data)
			clear(data)
		case "finish":
			r.Finish()
		case "fail":
			must(c, r.FailValue(reasonValue(a.At(2))))
		case "cancel":
			must(c, r.CancelValue(reasonValue(a.At(2))))
		default:
			c.Fatal("unknown operation")
		}
	}
	must(c, session.Finalize(c.Context()))
	result := expandCapture(c, &contracts.DumpWriteCapture{Exchanges: session.Exchanges()})
	c.Check(result.Field("exchanges"), nil)
}
