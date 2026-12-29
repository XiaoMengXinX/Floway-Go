package common

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestStageWebSocketMessage(t *testing.T) {
	t.Parallel()
	text := WSTextMessage(jsonx.FromUTF16([]uint16{'x', 0xd800}))
	if WebSocketMessageText(text) != text.Text || string(WebSocketMessageBytes(text)) != "x�" {
		t.Fatal("text encoding")
	}
	binary := httpx.Message{Binary: true, Data: []byte{0xef, 0xbb, 0xbf, 0xe2, 0x82, 'z'}}
	if WebSocketMessageText(binary) != "�z" || &WebSocketMessageBytes(binary)[0] != &binary.Data[0] {
		t.Fatal("binary decoding or ownership")
	}
}

func TestStageWebSocketSession(t *testing.T) {
	for _, mode := range []string{"eof", "abort", "message failure", "close failure", "handler close", "create failure", "panic"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			host := stageHost(t, ctx)
			broken := errors.New("broken")
			in, err := pipeline.NewStream(&host.Scope, pipeline.StreamOptions{}, func(ctx context.Context, _ *pipeline.Scope, y pipeline.Yield[httpx.Message]) error {
				if mode == "abort" {
					<-ctx.Done()
					return nil
				}
				y.Ok(WSTextMessage("a"))
				y.Ok(httpx.Message{Binary: true, Data: []byte("b")})
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			var closes atomic.Int32
			var emit func(httpx.Message) bool
			stage := NewWebSocketSessionStage(WebSocketSessionOptions{
				Name: "session", Headers: pipeline.Headers{pipeline.Plain("out", "v")},
				CreateSession: func(c WebSocketSessionContext) (WebSocketSessionHandler, error) {
					if c.URL != "/ws" || !c.Headers.Has("in") || c.Scope.Services() == nil {
						t.Error("invalid session context")
					}
					emit = c.Emit
					if mode == "create failure" {
						return WebSocketSessionHandler{}, broken
					}
					if mode == "abort" {
						cancel(broken)
					}
					return WebSocketSessionHandler{
						OnMessage: func(m httpx.Message) error {
							switch mode {
							case "message failure":
								return broken
							case "panic":
								panic(broken)
							case "handler close":
								c.Emit(WSTextMessage("done"))
								c.Close()
								return nil
							}
							c.Emit(WSTextMessage(WebSocketMessageText(m)))
							return nil
						},
						OnClose: func() error {
							closes.Add(1)
							if mode == "message failure" {
								return errors.New("secondary")
							}
							if mode == "close failure" {
								return broken
							}
							if mode == "eof" {
								c.Emit(WSTextMessage("last"))
							}
							return nil
						},
					}, nil
				},
			})
			request := pipeline.NewRecord(InboundHTTPURL.Of("/ws"), core.InboundHTTPHeaders.Of(pipeline.Headers{pipeline.Plain("in", "v")}), InboundWSMessages.Of(in))
			reply := InboundWSResponseKey.Get(stageResult(t, stageCall(t, host, &GatewayWebSocketServices{}, request, InboundWSResponse, stage)))
			if !reply.Headers.Has("out") || emit != nil {
				t.Fatal("headers or eager session")
			}
			messages, err := readStageStream[httpx.Message](t, host, reply.Messages)
			if mode == "create failure" {
				if err != broken || closes.Load() != 0 {
					t.Fatal(err, closes.Load())
				}
				return
			}
			if closes.Load() != 1 || emit(WSTextMessage("late")) {
				t.Fatal("session close")
			}
			switch mode {
			case "message failure", "close failure", "panic":
				if !errors.Is(err, broken) {
					t.Fatal(err)
				}
			case "abort":
				if err != nil || len(messages) != 0 {
					t.Fatal(messages, err)
				}
			case "handler close":
				if err != nil || len(messages) != 1 || messages[0].Text != "done" {
					t.Fatal(messages, err)
				}
			case "eof":
				if err != nil || len(messages) != 3 || messages[0].Text != "a" || messages[1].Text != "b" || messages[2].Text != "last" {
					t.Fatal(messages, err)
				}
			}
		})
	}
}
