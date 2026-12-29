package openaichatcompletions

import (
	"bytes"
	"context"
	"errors"
	"io"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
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
		if api == core.AnthropicMessages {
			req = core.UpstreamAnthropicRequest
			stages = append(stages, core.AttachAnthropicBetaHeaderStage)
		}
		decode = core.NewDecodeProtocolResponseStage(api, core.DecodeResponseOptions{})
	}
	build := core.NewBuildHTTPRequestStage(api, core.BuildHTTPRequestOptions{Build: func(in core.BuildInput) (core.HTTPRequest, error) {
		body := object(in.Payload).ShallowCopy()
		body.Set("model", in.Model.Field("upstreamModelId"))
		url := text(object(in.Upstream.Config), "baseUrl") + "/" + string(api)
		return core.HTTPRequest{URL: url, Method: "POST", Headers: in.Headers, Body: protocol.HTTPRequestBody{Kind: protocol.BodyJSON, Value: body}}, nil
	}})
	return p.MustCompose(p.PipelineDef{Name: "mock:" + string(api), Spaces: []*p.Space{core.UpstreamSpace, api.Space()},
		Request: req.With(core.InboundHTTPHeaders.Required()), Response: core.OperationResponseSpec,
		Stages: append(stages, build, decode, core.ReadHTTPResponseStage, core.SendHTTPStage)})
}

type fixtureFiles struct {
	platform.FileStore
	files *j.Object
}

func (f fixtureFiles) Get(_ context.Context, key string) ([]byte, error) {
	b, _ := f.files.Field(key).([]byte)
	return b, nil
}

func (f fixtureFiles) GetStream(ctx context.Context, key string) (io.ReadCloser, error) {
	b, _ := f.Get(ctx, key)
	if b == nil {
		return nil, nil
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func number(o *j.Object, key string) int {
	n, _ := j.ReadSafeInteger(o.Field(key))
	return int(n)
}

type exchanges struct {
	cases, requests, trace *j.Array
	cancel                 context.CancelCauseFunc
	mu                     sync.Mutex
}

func (x *exchanges) event(parts ...any) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.trace.Append(j.NewArray(parts...))
}

func (x *exchanges) abort() {
	x.event("abort")
	x.cancel(errors.New("client gone"))
}

func transportError(o *j.Object) error {
	err := errors.New(text(o, "message"))
	if o.Field("type") == "transport" {
		return httpx.NewTransportError(err)
	}
	return err
}

func (x *exchanges) fetcher(u *shared.UpstreamSnapshot) httpx.Fetcher {
	return func(ctx context.Context, url string, init httpx.FetchInit) (*httpx.Response, error) {
		i := x.requests.Len()
		if i >= x.cases.Len() {
			return nil, errors.New("unexpected request " + url)
		}
		x.event("http.request", i)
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
		exchange := object(x.cases.At(i))
		time.Sleep(time.Duration(number(exchange, "sleep")) * time.Millisecond)
		if exchange.Has("abort") {
			x.abort()
			<-ctx.Done()
			return nil, httpx.AbortReason(ctx)
		}
		if problem := child(exchange, "error"); problem != nil {
			return nil, transportError(problem)
		}
		response := child(exchange, "response")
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
			b.x.event("http.cancelBody", b.index)
		}
		close(b.closed)
	})
	return nil
}

func (b *exchangeBody) Read(buf []byte) (int, error) {
	for len(b.pending) == 0 {
		if len(b.parts) == 0 {
			b.ended.Store(true)
			b.x.event("http.eof", b.index)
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
				return 0, transportError(child(v, "error"))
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
