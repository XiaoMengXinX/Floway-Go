package geminigeneratecontent

import (
	"context"
	"errors"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"io"
	"regexp"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"

	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func fixtureUpstream(api core.ProtocolOp) *p.Pipeline {
	req := core.UpstreamRequest
	stages := []p.Stage{core.NewFilterInboundHeadersStage("", core.HeaderNames("x-keep", "anthropic-beta"), core.HeadersMatching(regexp.MustCompile("^x-re-")))}
	var decode *p.Step
	switch api {
	case core.OpenAIResponses:
		req = core.UpstreamOpenAIResponsesRequest
		decode = core.NewDecodeOpenAIResponsesStage(core.DecodeOpenAIResponsesOptions{})
	default:
		if api == core.AnthropicMessages || api == core.AnthropicMessagesCountTokens {
			req = core.UpstreamAnthropicRequest
			stages = append(stages, core.AttachAnthropicBetaHeaderStage)
		}
		decode = core.NewDecodeProtocolResponseStage(api, core.DecodeResponseOptions{})
	}
	build := core.NewBuildHTTPRequestStage(api, core.BuildHTTPRequestOptions{Build: func(in core.BuildInput) (core.HTTPRequest, error) {
		var body object
		if req, ok := in.Payload.(*openaiimages.EditsRequest); ok {
			images := j.NewArray()
			for _, image := range req.Images {
				file := image.File
				data := j.NewObject()
				for i, b := range file.Bytes {
					data.Set(strconv.Itoa(i), j.Int(int64(b)))
				}
				images.Append(fields("type", string(image.Kind), "file", fields("name", file.Name, "mediaType", file.MediaType, "bytes", data)))
			}
			body = fields("images", images, "parameters", req.Parameters)
		} else {
			body = as(in.Payload).ShallowCopy()
		}
		body.Set("model", in.Model.Field("upstreamModelId"))
		url := str(as(in.Upstream.Config), "baseUrl") + "/" + string(api)
		return core.HTTPRequest{URL: url, Method: "POST", Headers: in.Headers, Body: protocol.HTTPRequestBody{Kind: protocol.BodyJSON, Value: body}}, nil
	}})
	return p.MustCompose(p.PipelineDef{Name: "mock:" + string(api), Spaces: []*p.Space{core.UpstreamSpace, api.Space()},
		Request: req.With(core.InboundHTTPHeaders.Required()), Response: core.OperationResponseSpec,
		Stages: append(stages, build, decode, core.ReadHTTPResponseStage, core.SendHTTPStage)})
}

type exchanges struct {
	*fixture
	cases, requests *j.Array
}

func (x *exchanges) fetcher(u *shared.UpstreamSnapshot) httpx.Fetcher {
	return func(ctx context.Context, url string, init httpx.FetchInit) (*httpx.Response, error) {
		i := x.requests.Len()
		if i >= x.cases.Len() {
			return nil, errors.New("unexpected request " + url)
		}
		x.record("http.request", i)
		r, err := init.Body.Open(ctx)
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			return nil, err
		}
		x.requests.Append(fields("upstreamId", u.ID, "url", url, "method", init.Method, "headers", coretest.Value(init.Headers), "body", body))
		exchange := as(x.cases.At(i))
		time.Sleep(time.Duration(number(exchange, "sleep")) * time.Millisecond)
		if exchange.Has("abort") {
			x.abort()
			<-ctx.Done()
			return nil, httpx.AbortReason(ctx)
		}
		if problem := field(exchange, "error"); problem != nil {
			return nil, exchangeError(problem)
		}
		response := field(exchange, "response")
		var headers []httpx.HeaderLine
		for _, h := range coretest.Headers(response.Field("headers")) {
			headers = append(headers, httpx.HeaderLine{Name: h.Name, Value: h.Reveal()})
		}
		res := &httpx.Response{URL: url, Status: number(response, "status"), Headers: httpx.NewHeaders(headers)}
		if parts, ok := response.Array("body"); ok {
			res.Body = &exchangeBody{x: x, index: i, parts: parts.Items(), closed: make(chan struct{})}
		}
		return res, nil
	}
}

type exchangeBody struct {
	x       *exchanges
	index   int
	parts   []any
	pending []byte
	ended   atomic.Bool
	once    sync.Once
	closed  chan struct{}
}

func (b *exchangeBody) Close() error {
	b.once.Do(func() {
		if !b.ended.Load() {
			b.x.record("http.cancelBody", b.index)
		}
		close(b.closed)
	})
	return nil
}
func (b *exchangeBody) Read(buf []byte) (int, error) {
	for len(b.pending) == 0 {
		if len(b.parts) == 0 {
			b.ended.Store(true)
			b.x.record("http.eof", b.index)
			return 0, io.EOF
		}
		part := b.parts[0]
		b.parts = b.parts[1:]
		switch v := part.(type) {
		case string:
			b.pending = []byte(v)
		case []byte:
			b.pending = v
		case *j.Object:
			switch {
			case v.Has("error"):
				b.ended.Store(true)
				return 0, exchangeError(field(v, "error"))
			case v.Has("abort"):
				b.x.abort()
				<-b.closed
				return 0, io.EOF
			case v.Has("sleep"):
				select {
				case <-b.closed:
					return 0, io.EOF
				case <-time.After(time.Duration(number(v, "sleep")) * time.Millisecond):
				}
			default:
				return 0, errors.New("unknown body step")
			}
		}
	}
	n := copy(buf, b.pending)
	b.pending = b.pending[n:]
	return n, nil
}
