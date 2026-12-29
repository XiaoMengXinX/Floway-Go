package common

import (
	"bytes"
	"context"
	"runtime/debug"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func WSTextMessage(text string) httpx.Message { return httpx.Message{Text: text} }

func WebSocketMessageBytes(m httpx.Message) []byte {
	if m.Binary {
		return m.Data
	}
	return shared.UTF8Bytes(m.Text)
}

func WebSocketMessageText(m httpx.Message) string {
	if !m.Binary {
		return m.Text
	}
	return shared.DecodeUTF8Lossy(bytes.TrimPrefix(m.Data, []byte("\uFEFF")))
}

type WebSocketSessionContext struct {
	Scope   *pipeline.StageScope
	URL     string
	Headers pipeline.Headers
	Emit    func(httpx.Message) bool
	Close   func()
}

type WebSocketSessionHandler struct {
	OnMessage func(httpx.Message) error
	OnClose   func() error
}

type WebSocketSessionOptions struct {
	Name          string
	Headers       pipeline.Headers
	CreateSession func(WebSocketSessionContext) (WebSocketSessionHandler, error)
}

func NewWebSocketSessionStage(options WebSocketSessionOptions) *pipeline.Terminal {
	return pipeline.MustTerminal(pipeline.TerminalDef{
		Name: options.Name, Request: InboundWSRequest, Response: InboundWSResponse,
		Execute: func(_ context.Context, req pipeline.Record, s *pipeline.StageScope) (pipeline.Record, error) {
			inbound := InboundWSMessages.Get(req)
			url, headers := InboundHTTPURL.Get(req), core.InboundHTTPHeaders.Get(req)
			outbound, err := pipeline.NewStream(s, pipeline.StreamOptions{MoveResources: []pipeline.Resource{inbound}}, func(ctx context.Context, p *pipeline.StageScope, yield pipeline.Yield[httpx.Message]) error {
				reader, err := inbound.Open(p)
				if err != nil {
					return err
				}
				q := NewAsyncMessageQueue[httpx.Message]()
				session, err := options.CreateSession(WebSocketSessionContext{
					Scope: p, URL: url, Headers: headers, Close: q.Close,
					Emit: func(m httpx.Message) bool { return ctx.Err() == nil && q.Push(m) },
				})
				if err != nil {
					return err
				}
				return runWebSocketSession(ctx, reader, q, session, yield)
			})
			if err != nil {
				return pipeline.Record{}, err
			}
			response := WSResponseValue{Headers: options.Headers, Messages: outbound}
			return pipeline.NewRecord(InboundWSResponseKey.Of(response)), nil
		},
	})
}

// The inbound pump runs outside the producer goroutine's panic boundary.
func sessionCallback(f func() error) (err error) {
	defer func() {
		if cause := recover(); cause != nil {
			err = &pipeline.PanicError{Value: cause, Stack: debug.Stack()}
		}
	}()
	return f()
}

func runWebSocketSession(ctx context.Context, reader *pipeline.Reader[httpx.Message], out *AsyncMessageQueue[httpx.Message], handler WebSocketSessionHandler, yield pipeline.Yield[httpx.Message]) (resultErr error) {
	closeOnce := sync.OnceValue(func() error {
		if handler.OnClose == nil {
			return nil
		}
		return sessionCallback(handler.OnClose)
	})
	stopAbort := context.AfterFunc(ctx, out.Abort)
	pump, stopPump := context.WithCancel(ctx)
	defer func() {
		stopPump()
		stopAbort()
		out.Abort()
		if err := reader.Discard(); err != nil {
			resultErr = err
			return
		}
		closeOnce()
	}()
	go func() {
		pumpErr := sessionCallback(func() error {
			for pump.Err() == nil {
				pending := reader.Start()
				select {
				case <-pump.Done():
					return nil
				case <-pending.Done():
				}
				item, ok, err := pending.Wait()
				if err != nil || !ok || pump.Err() != nil {
					return err
				}
				if err := handler.OnMessage(item.Value); err != nil {
					return err
				}
			}
			return nil
		})
		if pumpErr != nil && pump.Err() == nil {
			out.Fail(pumpErr)
		}
		if err := closeOnce(); err != nil && pumpErr == nil && pump.Err() == nil {
			out.Fail(err)
		}
		out.Close()
	}()
	for {
		next := <-out.Shift()
		if next.Err != nil {
			return next.Err
		}
		if next.Done || ctx.Err() != nil {
			return nil
		}
		yield.Ok(next.Value)
	}
}
