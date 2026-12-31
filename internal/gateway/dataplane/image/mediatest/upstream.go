package mediatest

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
)

type exchanges struct {
	cancelled           bool
	env                 *Environment
	replies, dispatches *j.Array
	next                int
	mu                  sync.Mutex
}

func (x *exchanges) trace(name string, index int) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.env.Trace.Append(j.NewArray(name, j.Int(int64(index))))
}

func (x *exchanges) abort() {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.env.Abort()
}

func (x *exchanges) upstream(op core.ProtocolOp) *pipeline.Pipeline {
	request := common.GatewayTargetRequest
	build := core.NewBuildHTTPRequestStage(op, core.BuildHTTPRequestOptions{
		Needs: pipeline.Spec{core.InboundHTTPHeaders.Required()},
		Build: func(in core.BuildInput) (core.HTTPRequest, error) {
			x.dispatches.Append(Obj("upstreamId", in.Upstream.ID, "op", op, "model", in.Model.Field("id"), "headers", coretest.Value(core.InboundHTTPHeaders.Get(in.Extra)), "payload", Payload(in.Payload)))
			return core.HTTPRequest{URL: "https://" + in.Upstream.ID + ".example/" + string(op), Method: "POST", Body: protocol.HTTPRequestBody{Kind: protocol.BodyNone}}, nil
		},
	})
	return pipeline.MustCompose(pipeline.PipelineDef{Name: "media:" + string(op), Spaces: []*pipeline.Space{core.UpstreamSpace, op.Space()}, Request: request, Response: core.OperationResponseSpec,
		Stages: []pipeline.Stage{build, core.NewDecodeProtocolResponseStage(op, core.DecodeResponseOptions{}), core.ReadHTTPResponseStageFor(op), core.SendHTTPStage}})
}

func exchangeError(o *j.Object) error {
	err := errors.New(Text(o, "message"))
	if o.Field("type") == "transport" {
		return httpx.NewTransportError(err)
	}
	return err
}

func (x *exchanges) fetch(ctx context.Context, _ string, _ httpx.FetchInit) (*httpx.Response, error) {
	i := x.next
	x.next++
	x.trace("request", i)
	if i >= x.replies.Len() {
		return nil, errors.New("unexpected outbound request")
	}
	reply := x.replies.At(i).(*j.Object)
	time.Sleep(time.Duration(Num(reply, "sleep")) * time.Millisecond)
	if reply.Field("abort") == true {
		x.abort()
		<-ctx.Done()
		return nil, context.Cause(ctx)
	}
	if e, ok := reply.Object("error"); ok {
		return nil, exchangeError(e)
	}
	res := &httpx.Response{Status: Num(reply, "status"), Headers: headers(reply)}
	if list, ok := reply.Array("body"); ok {
		res.Body = &responseBody{exchanges: x, index: i, ctx: ctx, chunks: list.Items(), closed: make(chan struct{})}
	}
	return res, nil
}

type responseBody struct {
	*exchanges
	ctx       context.Context
	index     int
	chunks    []any
	remaining bytes.Reader
	closed    chan struct{}
	once      sync.Once
}

func (b *responseBody) Close() error {
	b.once.Do(func() { b.trace("cancelBody", b.index); close(b.closed) })
	return nil
}

func (b *responseBody) Read(p []byte) (int, error) {
	for b.remaining.Len() == 0 {
		select {
		case <-b.closed:
			return 0, io.EOF
		default:
		}
		if len(b.chunks) == 0 {
			b.once.Do(func() { b.trace("eof", b.index); close(b.closed) })
			return 0, io.EOF
		}
		chunk := b.chunks[0]
		b.chunks = b.chunks[1:]
		switch v := chunk.(type) {
		case string:
			b.remaining.Reset([]byte(v))
		case []byte:
			b.remaining.Reset(v)
		case *j.Object:
			if e, ok := v.Object("error"); ok {
				return 0, exchangeError(e)
			}
			if v.Field("abort") == true {
				b.abort()
				<-b.ctx.Done()
				return 0, context.Cause(b.ctx)
			}
			select {
			case <-time.After(time.Duration(Num(v, "sleep")) * time.Millisecond):
			case <-b.closed:
				return 0, io.EOF
			}
		}
	}
	return b.remaining.Read(p)
}
