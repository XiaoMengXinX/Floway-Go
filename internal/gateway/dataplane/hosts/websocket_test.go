package hosts

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
)

type mockSocket struct {
	sent     []httpx.Message
	failSend bool
	code     int
	reason   string
}

func (*mockSocket) ReadyState() int { return 1 }
func (s *mockSocket) Send(m httpx.Message) error {
	if s.failSend {
		return errors.New("send failed")
	}
	s.sent = append(s.sent, m)
	return nil
}
func (s *mockSocket) Close(code int, reason string) error {
	s.code, s.reason = code, reason
	return nil
}

func TestUpgradeRequired(t *testing.T) {
	t.Parallel()
	r := mockRequest(t.Context(), "GET")
	w := httptest.NewRecorder()
	if err := ServePipelineWebSocket(w, r, nil, Options{}); err != nil || w.Code != 426 || w.Body.String() != `{"error":"Expected Upgrade: websocket"}` {
		t.Fatal(err, w.Code, w.Body)
	}
	r.Header.Set("Upgrade", "websocket")
	if err := ServePipelineWebSocket(w, r, nil, Options{}); err == nil || err.Error() != "WebSocket upgrade resolver not initialized" {
		t.Fatal(err)
	}
}

func TestWebSocketSession(t *testing.T) {
	const binaryJSON = "\ufeff\"a\xff\""
	for _, mode := range []string{"echo", "server failure", "upgrade failure", "close before open", "send failure", "late open", "call failure"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r := mockRequest(ctx, "GET")
			r.Header.Set("Upgrade", "WebSocket")
			auth, err := requestAuth(r.Context())
			if err != nil {
				t.Fatal(err)
			}
			var a archive
			opts := a.options()
			var handlers gwruntime.WebSocketHandlers
			broken := errors.New("broken")
			opts.Resolvers.Upgrade = func(_ http.ResponseWriter, _ *http.Request, h gwruntime.WebSocketHandlers, headers []httpx.HeaderLine) error {
				if !slices.Equal(headers, []httpx.HeaderLine{{Name: "X-Up", Value: "1"}, {Name: "X-Up", Value: "2"}}) {
					t.Error(headers)
				}
				handlers = h
				if mode == "upgrade failure" {
					return broken
				}
				return nil
			}
			stage := common.NewWebSocketSessionStage(common.WebSocketSessionOptions{
				Name: "echo", Headers: pipeline.Headers{pipeline.Plain("X-Up", "1"), pipeline.Plain("X-Up", "2")},
				CreateSession: func(c common.WebSocketSessionContext) (common.WebSocketSessionHandler, error) {
					if c.URL != "http://example.com/v1/example?query=1" || c.Headers.Has("authorization") || !c.Headers.Has("X-Test") {
						t.Error(c.URL, c.Headers)
					}
					if mode == "late open" {
						return common.WebSocketSessionHandler{}, broken
					}
					if mode == "send failure" {
						c.Emit(httpx.Message{Text: "early"})
					}
					ws := pipeline.ServicesOf[*common.GatewayWebSocketServices](c.Scope)
					var first *common.GatewayServices
					return common.WebSocketSessionHandler{OnMessage: func(m httpx.Message) error {
						if mode == "server failure" {
							return broken
						}
						result, err := ws.BeginJSONTurn(common.TurnOptions{Auth: auth, Message: m, StartedAt: time.Now()})
						if err != nil {
							return err
						}
						if result.ParseError != nil {
							return result.ParseError
						}
						if m.Binary && result.Value != "a�" {
							t.Error(result.Value)
						}
						turn := result.Services
						if first == nil {
							first = turn
						} else if first.WebSocket != turn.WebSocket || first.LocalWebSearch == turn.LocalWebSearch || first.LocalWebSearch == nil || turn.LocalWebSearch == nil || first.FileStore != turn.FileStore || first.Dump == turn.Dump {
							t.Error("turn service lifetime")
						}
						turn.Dump.RecordSentPayloadBytes(int64(len(common.WebSocketMessageBytes(m))))
						result.Finish(new(200), nil)
						c.Emit(m)
						if m.Binary {
							c.Close()
						}
						return nil
					}}, nil
				},
			})
			if mode == "call failure" {
				stage = pipeline.MustTerminal(pipeline.TerminalDef{Name: "failed", Request: common.InboundWSRequest, Response: common.InboundWSResponse, Execute: func(context.Context, pipeline.Record, *pipeline.StageScope) (pipeline.Record, error) {
					return pipeline.Record{}, broken
				}})
			}
			entry := compile(t, common.InboundWSRequest, common.InboundWSResponse, stage)
			err = ServePipelineWebSocket(httptest.NewRecorder(), r, entry, opts)
			cancel()
			if mode == "upgrade failure" || mode == "call failure" {
				a.work.Wait()
				if !errors.Is(err, broken) {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			socket := &mockSocket{failSend: mode == "send failure"}
			switch mode {
			case "close before open":
				handlers.OnClose(httpx.CloseInfo{}, socket)
				handlers.OnError(broken, socket)
				handlers.OnMessage(httpx.Message{Text: "ignored"}, socket)
				handlers.OnOpen(socket)
			case "late open":
				a.work.Wait()
				handlers.OnOpen(socket)
			case "send failure":
				handlers.OnOpen(socket)
			default:
				handlers.OnMessage(httpx.Message{Text: `"first"`}, socket)
				handlers.OnMessage(httpx.Message{Binary: true, Data: []byte(binaryJSON)}, socket)
			}
			a.work.Wait()
			switch mode {
			case "server failure", "late open":
				if socket.code != 1011 || socket.reason != "Internal server error" {
					t.Fatal(socket)
				}
			case "send failure":
				if socket.code != 0 || len(socket.sent) != 0 {
					t.Fatal(socket)
				}
			case "close before open":
				if socket.code != 1000 || len(socket.sent) != 0 {
					t.Fatal(socket)
				}
			default:
				if socket.code != 1000 || socket.reason != "" || len(socket.sent) != 2 || socket.sent[0].Text != `"first"` || !socket.sent[1].Binary || !slices.Equal(socket.sent[1].Data, []byte(binaryJSON)) {
					t.Fatal(socket)
				}
				if len(a.writes) != 2 {
					t.Fatal("turn count", len(a.writes))
				}
				slices.SortFunc(a.writes, func(a, b contracts.DumpWriteRecord) int {
					return bytes.Compare(a.Request.Body.Bytes, b.Request.Body.Bytes)
				})
				for i, data := range []string{`"first"`, binaryJSON} {
					entry := a.writes[i]
					if entry.Request.Method != "WS" || entry.Request.Path != "/v1/example" || string(entry.Request.Body.Bytes) != data || entry.Capture.Response != nil || entry.Meta.Field("requestBytes") != jsonx.Int(int64(len(data))) || entry.Meta.Field("responseBytes") != jsonx.Int(int64(len(data))) || len(entry.Response.Headers) != 0 {
						t.Fatal(entry)
					}
				}
			}
		})
	}
}

type blockingArchive struct {
	archive
	started, release, second chan struct{}
}

func (s *blockingArchive) Put(ctx context.Context, key string, r contracts.DumpWriteRecord) error {
	if key == "first" {
		close(s.started)
		<-s.release
	} else {
		close(s.second)
	}
	return s.archive.Put(ctx, key, r)
}
func TestConcurrentTurnDumps(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &blockingArchive{started: make(chan struct{}), release: make(chan struct{}), second: make(chan struct{})}
		host := pipeline.NewHost(t.Context(), pipeline.HostOptions{})
		defer host.Close()
		writes := turnDumps{host: host, ctx: t.Context(), packs: newConnectionPacks(nil)}
		submit := func(key string) {
			acc, err := dump.NewDumpAccumulator(t.Context(), key, dump.RequestSnapshot{}, nil, 0, dump.AccumulatorOptions{Store: store, Broker: store})
			if err != nil {
				t.Fatal(err)
			}
			writes.finish(acc, new(200), nil)
		}
		submit("first")
		<-store.started
		submit("second")
		<-store.second
		close(store.release)
		writes.drain()
		if len(store.writes) != 2 {
			t.Fatal(len(store.writes))
		}
	})
}
