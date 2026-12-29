// Package mediatest adapts media vectors to the gateway's wire types.
package mediatest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiaudio"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

func Obj(fields ...any) *j.Object {
	o := j.NewObject()
	for i := 0; i < len(fields); i += 2 {
		o.Set(fields[i].(string), testvec.Normalize(fields[i+1]))
	}
	return o
}

func Text(o *j.Object, key string) string { s, _ := o.String(key); return s }

func Num(o *j.Object, key string) int { n, _ := j.ReadSafeInteger(o.Field(key)); return int(n) }

func Array(o *j.Object, key string) *j.Array { a, _ := o.Array(key); return a }

func Usage(c *testvec.Case, opts common.MeteringUsageOptions) {
	ctx := common.MeteringStreamUsageContext{Identity: contracts.MeteredModelIdentity{Model: "m", Upstream: "u"}}
	data := testvec.Arg[*j.Object](c, 1)
	var entries []common.UsageEntry
	var err error
	switch symbol := Text(c.Raw, "symbol"); {
	case strings.HasSuffix(symbol, ".createStreamAccumulator"):
		a, e := opts.CreateStreamAccumulator(ctx)
		if e != nil {
			c.Fatal(e)
		}
		for _, event := range testvec.Arg[*j.Array](c, 0).All() {
			if err = a.Observe(openaiaudio.StreamItem{Event: event.(*j.Object)}); err != nil {
				c.Check(nil, err)
				return
			}
		}
		entries, err = a.Finish(common.StreamUsageCompletionStatus{CompletedNormally: data.Field("completedNormally") == true, Aborted: data.Field("aborted") == true, Panicked: data.Field("panicked") == true})
	case strings.HasSuffix(symbol, ".extractFromError"):
		if h, ok := data.Object("head"); ok {
			ctx.Head = &core.ResponseHead{Status: Num(h, "status")}
		}
		e := &core.OperationError{Kind: core.FailureKind(Text(testvec.Arg[*j.Object](c, 0), "kind"))}
		entries, err = opts.ExtractFromError(e, common.MeteringUsageContext{MeteringStreamUsageContext: ctx})
	default:
		entries, err = opts.ExtractFromResult(c.JSArg(0), common.MeteringUsageContext{MeteringStreamUsageContext: ctx})
	}
	out := j.NewArray()
	for _, e := range entries {
		out.Append(Obj("identity", Obj("model", e.Identity.Model, "upstream", e.Identity.Upstream, "pricing", e.Identity.Pricing), "quantities", e.Quantities))
	}
	c.Check(out, err)
}

func fileValue(f *protocol.UploadedFile) *j.Object {
	o := Obj("name", f.Name, "mediaType", f.MediaType)
	if f.Lazy != nil {
		o.Set("lazyBase64", f.Lazy.Base64)
		o.Set("byteLength", j.Int(f.Lazy.ByteLength))
	} else {
		o.Set("bytes", f.Bytes)
	}
	return o
}

func sourceValue(s openaiimages.EditsSource) *j.Object {
	if s.File != nil {
		return Obj("type", s.Kind, "file", fileValue(s.File))
	}
	return Obj("type", s.Kind, "reference", s.Reference)
}

func Payload(v any) any {
	switch p := v.(type) {
	case *openaiimages.EditsRequest:
		a := j.NewArray()
		for _, src := range p.Images {
			a.Append(sourceValue(src))
		}
		out := Obj("images", a)
		if p.Mask != nil {
			out.Set("mask", sourceValue(*p.Mask))
		}
		out.Set("parameters", p.Parameters)
		return out
	case *openaiaudio.TranscriptionRequest:
		a := j.NewArray()
		for _, part := range p.Entries {
			entry := Obj("name", part.Name)
			if part.ContentType != nil {
				entry.Set("contentType", *part.ContentType)
			}
			if part.File != nil {
				entry.Set("value", fileValue(part.File))
			} else {
				entry.Set("value", part.Value)
			}
			a.Append(entry)
		}
		return Obj("entries", a)
	case *protocol.UploadedFile:
		return fileValue(p)
	}
	return v
}

func source(o *j.Object) openaiimages.EditsSource {
	s := openaiimages.EditsSource{Kind: openaiimages.EditsSourceKind(Text(o, "type"))}
	s.Reference, _ = o.Object("reference")
	if f, ok := o.Object("file"); ok {
		body := coretest.RequestBody(Obj("kind", "multipart", "parts", j.NewArray(Obj("name", "image", "value", f))))
		s.File = body.Parts[0].File
	}
	return s
}

func Sources(a *j.Array) []openaiimages.EditsSource {
	var list []openaiimages.EditsSource
	for _, v := range a.All() {
		list = append(list, source(v.(*j.Object)))
	}
	return list
}

func edits(o *j.Object) *openaiimages.EditsRequest {
	p := &openaiimages.EditsRequest{Images: Sources(Array(o, "images"))}
	p.Parameters, _ = o.Object("parameters")
	if mask, ok := o.Object("mask"); ok {
		p.Mask = new(source(mask))
	}
	return p
}

type files struct {
	platform.FileStore
	values *j.Object
}

func (f files) Get(_ context.Context, key string) ([]byte, error) {
	b, _ := f.values.Field(key).([]byte)
	return b, nil
}

func (f files) GetStream(ctx context.Context, key string) (io.ReadCloser, error) {
	data, _ := f.Get(ctx, key)
	if data == nil {
		return nil, nil
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

type processor struct {
	trace   *j.Array
	failure string
}

func (p processor) CompressToWebP(_ context.Context, b []byte, target *platform.ImageSize) ([]byte, error) {
	p.trace.Append(j.NewArray("compressToWebp", j.Int(int64(len(b))), target))
	if p.failure != "" {
		return nil, errors.New(p.failure)
	}
	return []byte(fmt.Sprintf("webp%d", len(b))), nil
}

func headers(o *j.Object) *httpx.Headers {
	var lines []httpx.HeaderLine
	for _, h := range coretest.Headers(o.Field("headers")) {
		lines = append(lines, httpx.HeaderLine{Name: h.Name, Value: h.Reveal()})
	}
	return httpx.NewHeaders(lines)
}

type Environment struct {
	Services        *common.GatewayServices
	Trace, Requests *j.Array
	Context         context.Context
	Abort           func()
}

func NewEnvironment(c *testvec.Case) *Environment {
	ctx, cancel := context.WithCancelCause(c.Context())
	c.Cleanup(func() { cancel(nil) })
	e := &Environment{Context: ctx, Trace: j.NewArray(), Requests: j.NewArray(), Services: &common.GatewayServices{}}
	e.Abort = func() {
		if ctx.Err() == nil {
			e.Trace.Append(j.NewArray("abort"))
			cancel(errors.New("client gone"))
		}
	}
	resources, _ := c.Field("resources").(*j.Object)
	fs, _ := c.Field("files").(*j.Object)
	e.Services.FileStore = files{values: fs}
	e.Services.ImageProcessor = processor{e.Trace, Text(c.Raw, "compressError")}
	e.Services.ExternalResourceFetcher = func(_ context.Context, url *weburl.URL) (*httpx.Response, error) {
		e.Requests.Append(url.String())
		obj, ok := resources.Object(url.String())
		if !ok {
			return &httpx.Response{Status: 404, Headers: httpx.NewHeaders(nil)}, nil
		}
		if obj.Field("abort") == true {
			e.Abort()
			return nil, context.Cause(ctx)
		}
		if v, ok := obj.String("throw"); ok {
			return nil, errors.New(v)
		}
		res := &httpx.Response{Status: Num(obj, "status"), Headers: headers(obj)}
		if res.Status == 0 {
			res.Status = 200
		}
		switch data := obj.Field("body").(type) {
		case []byte:
			res.Body = io.NopCloser(bytes.NewReader(data))
		case string:
			res.Body = io.NopCloser(strings.NewReader(data))
		}
		return res, nil
	}
	if c.Raw.Field("abort") == "start" {
		e.Abort()
	}
	return e
}
