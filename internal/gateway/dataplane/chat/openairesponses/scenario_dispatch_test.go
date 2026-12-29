package openairesponses

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"
	"testing/synctest"
	"time"

	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	media "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/image/mediatest"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type exchanges struct {
	mu              sync.Mutex
	idle            chan struct{}
	replies         *j.Array
	cursor          int
	requests, trace *j.Array
}

// Only one goroutine can call synctest.Wait at a time. A channel lets
// concurrent waiters block durably inside the test bubble.
func (x *exchanges) settle() {
	x.idle <- struct{}{}
	synctest.Wait()
	<-x.idle
}

// A cancelled reader drains already buffered events on the next turn.
// If the consumer is already settling a frame, it has finished that turn.
func (x *exchanges) startDrain() {
	select {
	case x.idle <- struct{}{}:
		synctest.Wait()
		<-x.idle
	default:
	}
}

func (x *exchanges) log(row *j.Array) { x.mu.Lock(); defer x.mu.Unlock(); x.trace.Append(row) }
func (x *exchanges) dispatch(api core.ProtocolOp) c.UpstreamDispatchTestHandler {
	return func(ctx context.Context, req p.Record, s *p.BranchScope) (p.Record, error) {
		request := media.Obj("op", string(api), "upstreamId", core.Upstream.Get(req).ID, "modelId", str(core.RequestModel.Get(req), "id"))
		if action, ok := core.Action.Lookup(req); ok {
			request.Set("action", string(action))
		}
		if beta, ok := core.AnthropicBeta.Lookup(req); ok {
			list := j.NewArray()
			for _, v := range beta {
				list.Append(v)
			}
			request.Set("anthropicBeta", list)
		}
		request.Set("payload", media.Payload(core.Payload.Get(req)))
		x.mu.Lock()
		i := x.cursor
		x.cursor++
		x.requests.Append(request)
		x.trace.Append(j.NewArray("upstream.request", j.Int(int64(i))))
		x.mu.Unlock()
		if i >= x.replies.Len() {
			return p.Record{}, fmt.Errorf("unexpected dispatch %d: %s", i, api)
		}
		reply := asObj(x.replies.At(i))
		want := str(reply, "op")
		if want == "" {
			want = string(op)
		}
		if want != string(api) {
			return p.Record{}, fmt.Errorf("dispatch %d expected %s, got %s", i, want, api)
		}
		dial := time.Now()
		send := func(r core.OperationResult) (p.Record, error) {
			return p.NewRecord(core.Response.Of(r), core.DialStartedAt.Of(dial)), nil
		}
		if reply.Field("wait") == "abort" {
			<-ctx.Done()
		} else if n := integer(reply.Field("sleepMs")); n > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(time.Duration(n) * time.Millisecond):
			}
		}
		if ctx.Err() != nil {
			return send(core.AbortedErrorResult(ctx, nil))
		}
		if thrown := obj(reply, "throw"); thrown != nil {
			return p.Record{}, j.TypeErrorf("%s", str(thrown, "message"))
		}
		if failure := obj(reply, "error"); failure != nil {
			e := operationFailure(failure)
			if data, ok := obj(failure, "body").String("base64"); ok {
				var err error
				e.Body.Bytes, err = base64.StdEncoding.DecodeString(data)
				if err != nil {
					return p.Record{}, err
				}
			}
			switch e.Kind {
			case core.FailureProtocol:
				e.Protocol = failure.Field("body")
			case core.FailureTransport:
				e.Head = nil
				e.Cause = httpx.NewTransportError(errors.New(str(failure, "message")))
			}
			return send(p.Err[core.OperationResponse](e))
		}
		head := core.ResponseHead{Status: 200, Headers: p.Headers{p.Plain("content-type", "application/json")}}
		events := arr(reply, "events")
		if events == nil {
			value := reply.Field("result")
			if api == core.AlphaSearch {
				value = operationFailure(j.NewObject(j.M("body", value))).Body
			}
			return send(core.OperationOK(head, value))
		}
		services := p.ServicesOf[*c.GatewayServices](s)
		stream, err := p.NewStream(&s.StageScope, p.StreamOptions{}, func(ctx context.Context, _ *p.StageScope, yield p.Yield[any]) error {
			interrupted := make(chan struct{})
			aborted := func() {
				x.log(j.NewArray("upstream.aborted", j.Int(int64(i))))
				yield.Err(protocol.AbortedStreamError(ctx))
			}
			draining := false
			for _, v := range events.All() {
				if !draining && ctx.Err() != nil {
					draining = true
					x.startDrain()
				}
				event := asObj(v)
				switch {
				case event.Has("$graceful"):
					response := event.Field("$graceful")
					unregister := services.GracefulInterrupt.Register(func(cb core.InterruptCallbacks) {
						x.log(j.NewArray("upstream.interrupt"))
						if response == "accept" {
							cb.OnAccepted()
						} else if response == "reject" {
							cb.OnRejected()
						}
						close(interrupted)
					})
					defer unregister()
				case event.Has("$sleepMs"):
					select {
					case <-ctx.Done():
						aborted()
						return nil
					case <-time.After(time.Duration(integer(event.Field("$sleepMs"))) * time.Millisecond):
					}
				case event.Field("$wait") == "interrupt":
					select {
					case <-ctx.Done():
						aborted()
						return nil
					case <-interrupted:
					}
				case event.Has("$wait"):
					<-ctx.Done()
					if event.Field("$wait") == "ignoreAbortMs" {
						time.Sleep(time.Duration(integer(event.Field("ms"))) * time.Millisecond)
						yield.Err(protocol.AbortedStreamError(ctx))
						return nil
					}
					aborted()
					return nil
				case event.Has("$err"):
					o := obj(event, "$err")
					e := streamError(o).(*protocol.StreamError)
					if e.Kind == protocol.StreamTransport {
						e.Cause = &core.TransportFailure{Kind: core.FailureTransport, Cause: errors.New(e.Message)}
					}
					e.Raw = str(o, "raw")
					yield.Err(e)
					return nil
				case event.Has("$throw"):
					return j.TypeErrorf("%s", str(obj(event, "$throw"), "message"))
				case api == core.OpenAIImagesGenerations || api == core.OpenAIImagesEdits:
					frame, _ := openaiimages.FrameToSSE(protocol.EventFrame(event))
					yield.Ok(openaiimages.StreamItem{Event: event, Frame: frame})
				default:
					yield.Ok(event)
				}
			}
			x.log(j.NewArray("upstream.eof", j.Int(int64(i))))
			return nil
		})
		if err != nil {
			return p.Record{}, err
		}
		return send(core.OperationOK(head, stream))
	}
}
func (x *exchanges) install() func() {
	handlers := map[core.ProtocolOp]c.UpstreamDispatchTestHandler{}
	for _, api := range []core.ProtocolOp{op, core.AnthropicMessages, core.GeminiGenerateContent, core.OpenAIChatCompletions, core.AlphaSearch, core.OpenAIImagesGenerations, core.OpenAIImagesEdits} {
		handlers[api] = x.dispatch(api)
	}
	old := c.SetDispatchUpstreamOverridesForTesting(c.UpstreamDispatchTestOverrides{"custom": handlers, "chatgpt": handlers})
	return func() { c.SetDispatchUpstreamOverridesForTesting(old) }
}
