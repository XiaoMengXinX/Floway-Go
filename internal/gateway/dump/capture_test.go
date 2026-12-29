package dump

import (
	"errors"
	"io"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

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

func expandCapture(c *testvec.Case, capture *contracts.DumpWriteCapture) *jsonx.Object {
	result := captureValue(capture)
	eachMessage(result, func(msg *jsonx.Object) {
		body := msg.Field("body").(contracts.DumpBlobBody)
		msg.Set("body", object("byteLength", jsonx.Int(body.Length()), "bytes", body.Bytes))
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
