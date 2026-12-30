package core_test

import (
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestAttemptRetention(t *testing.T) {
	for _, mode := range []string{"initial", "unarmed", "teardown", "timeout", "disarm", "abort", "prior-abort", "dispose"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client, disconnect := context.WithCancelCause(t.Context())
				defer disconnect(nil)
				scope, cancel := context.WithCancelCause(t.Context())
				gone, stop := errors.New("gone"), errors.New("stop")
				if mode == "initial" {
					cancel(stop)
				}
				var retained int
				var timeout error
				c := core.NewAttemptRetentionController(scope, client, time.Second, func() { retained++ }, func(err error) { timeout = err })
				defer c.Dispose()
				if mode != "unarmed" {
					c.Arm()
				}
				if mode == "prior-abort" {
					c.Abort(stop)
				}
				if mode != "teardown" {
					disconnect(gone)
				}
				if mode != "initial" && mode != "prior-abort" && (c.Signal().Err() != nil || c.ForegroundAborted() != (mode != "teardown")) {
					t.Fatal("client cancellation affected attempt")
				}
				cancel(stop)
				synctest.Wait()
				switch mode {
				case "initial", "unarmed", "teardown":
					disconnect(gone)
					if c.Retained() || retained != 0 || context.Cause(c.Signal()) != stop {
						t.Fatal("lost scope cancellation")
					}
					return
				}
				if !c.Retained() || retained != 1 {
					t.Fatal("expected one notification")
				}
				if mode == "prior-abort" {
					if context.Cause(c.Signal()) != stop {
						t.Fatal("retention replaced the first abort reason")
					}
					return
				}
				time.Sleep(999 * time.Millisecond)
				if c.Signal().Err() != nil {
					t.Fatal("premature timeout")
				}
				var want error
				switch mode {
				case "disarm":
					c.Disarm()
					want = gone
				case "abort":
					c.Abort(stop)
					want = stop
				case "dispose":
					c.Dispose()
					c.Arm()
					c.Disarm()
				}
				time.Sleep(time.Millisecond)
				synctest.Wait()
				if mode == "timeout" {
					if timeout == nil || timeout.Error() != "Client disconnect drain timeout" {
						t.Fatalf("timeout=%v", timeout)
					}
					want = timeout
				} else if timeout != nil {
					t.Fatalf("unexpected timeout: %v", timeout)
				}
				if !c.Retained() || retained != 1 || context.Cause(c.Signal()) != want {
					t.Fatalf("retained=%d cause=%v", retained, context.Cause(c.Signal()))
				}
			})
		})
	}
}

type retentionStore struct {
	prefixStore
	writes int
}

func (s *retentionStore) Upsert(context.Context, core.ResponsesSessionRecord) error {
	s.writes++
	return nil
}

type retentionSocket struct {
	*scriptedSocket
	onDiscard func()
}

func (s *retentionSocket) SetState(int64, any) { s.log("set") }

func (s *retentionSocket) Acquire(ctx context.Context, req core.WebSocketRequest) (core.WebSocketHandle, error) {
	h, err := s.scriptedSocket.Acquire(ctx, req)
	h.Connection = s
	return h, err
}
func (s *retentionSocket) Read(ctx context.Context) (httpx.Message, error) {
	if len(s.frames) == 0 {
		return httpx.Message{}, io.EOF
	}
	return s.scriptedSocket.Read(ctx)
}
func (*retentionSocket) CloseInfo() (httpx.CloseInfo, bool) { return httpx.CloseInfo{Code: 1006}, true }
func (s *retentionSocket) DiscardActive(string, error)      { s.onDiscard() }

func TestResponsesRetention(t *testing.T) {
	for _, mode := range []string{"eof", "503", "discard", "tail", "http"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			gone := errors.New("disconnected")
			c := core.NewAttemptRetentionController(ctx, ctx, time.Minute, nil, nil)
			defer c.Dispose()
			socket := &retentionSocket{scriptedSocket: &scriptedSocket{}}
			store := new(retentionStore)
			services := &core.UpstreamServices{AttemptRetention: c, WebSocket: socket, ResponsesSession: store}
			calls := 0
			socket.send = func(context.Context) error {
				calls++
				if mode == "503" || mode == "eof" {
					cancel(gone)
				}
				return nil
			}
			switch mode {
			case "503", "discard":
				socket.frames = []string{`{"type":"error","status":503}`}
				socket.onDiscard = func() {
					if mode != "discard" {
						t.Error("unexpected discard")
					}
					cancel(gone)
					<-c.Signal().Done()
				}
			case "tail":
				socket.frames = []string{`{"type":"response.created","response":{"id":"r"}}`, `{"type":"response.completed","response":{"id":"r","status":"completed","output":[{"type":"message","role":"assistant","content":[]}]}}`}
			case "http":
				services.WebSocket = nil
				services.Fetcher = func(*shared.UpstreamSnapshot) httpx.Fetcher {
					return func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
						calls++
						cancel(gone)
						return mockHTTP(503, "application/json", `{"error":{"message":"busy"}}`), nil
					}
				}
			}
			p, err := scenarioPipeline("openaiResponses:session", obj("retentionSeconds", jsonx.Int(60)))
			if err != nil {
				t.Fatal(err)
			}
			req := operationRequest(jsonx.NewObject()).With(core.Action.Of(core.ActionGenerate), core.InboundHTTPHeaders.Of(pipeline.Headers{}))
			host, result := runOperation(t, c.Signal(), pipeline.AssertAlways, p, req, services)
			if calls != 1 {
				t.Fatalf("sends=%d", calls)
			}
			if mode == "tail" {
				var last string
				for item, err := range openEvents(t, host, result).All() {
					if err != nil || item.Err != nil {
						t.Fatalf("event: %v %v", err, item.Err)
					}
					last, _ = item.Value.String("type")
					if last == "response.created" {
						cancel(gone)
					}
				}
				if last != "response.completed" || !c.Retained() || c.Signal().Err() != nil {
					t.Fatalf("last=%q cause=%v", last, context.Cause(c.Signal()))
				}
				socket.check(t, "read", "read")
				if store.writes != 0 {
					t.Fatalf("session writes=%d", store.writes)
				}
				return
			}
			failure := core.OperationErrorOf(result)
			if failure == nil || context.Cause(c.Signal()) != gone {
				t.Fatalf("failure=%+v cause=%v", failure, context.Cause(c.Signal()))
			}
			switch mode {
			case "eof":
				if failure.Kind != core.FailureTransport || !c.Retained() {
					t.Fatalf("EOF: %+v", failure)
				}
			case "discard":
				if failure.Kind != core.FailureAborted {
					t.Fatalf("discard: %+v", failure)
				}
			default:
				if failure.Head == nil || failure.Head.Status != 503 || !c.Retained() {
					t.Fatalf("503: %+v", failure)
				}
			}
		})
	}
}

func TestHTTPRetention(t *testing.T) {
	p, err := scenarioPipeline("raw", nil)
	if err != nil {
		t.Fatal(err)
	}
	compiled, err := pipeline.Compile(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		status int
		body   bool
	}{
		{"empty error", 199, false}, {"empty success", 200, false}, {"unopened success", 299, true}, {"unopened error", 300, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			gone := errors.New("gone")
			c := core.NewAttemptRetentionController(ctx, ctx, time.Minute, nil, nil)
			defer c.Dispose()
			host := pipeline.NewHost(c.Signal(), pipeline.HostOptions{Assertions: pipeline.AssertAlways})
			defer host.DrainBackground()
			defer host.Close()
			req := pipeline.NewRecord(core.Upstream.Of(&shared.UpstreamSnapshot{ID: "u"}), core.OutboundHTTPURL.Of("https://up.example"), core.OutboundHTTPMethod.Of("GET"), core.OutboundHTTPHeaders.Of(pipeline.Headers{}), core.OutboundHTTPBody.Of(common.HTTPRequestBody{Kind: common.BodyNone}))
			call := host.Run(compiled, req, &core.UpstreamServices{AttemptRetention: c, Fetcher: func(*shared.UpstreamSnapshot) httpx.Fetcher {
				return func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
					cancel(gone)
					res := mockHTTP(tc.status, "text/plain", "response")
					if !tc.body {
						res.Body = nil
					}
					return res, nil
				}
			}})
			defer host.Cancel(call)
			response, err := call.Wait()
			if err != nil {
				t.Fatal(err)
			}
			raw := core.OutboundHTTPRaw.Get(response)
			if raw.Err != nil || !c.Retained() {
				t.Fatalf("result=%+v", raw)
			}
			if tc.body {
				if c.Signal().Err() != nil {
					t.Fatal("disarmed before release")
				}
				if err := host.Discard(*raw.Value.Body); err != nil {
					t.Fatal(err)
				}
			}
			var want error
			if tc.status == 199 || tc.status == 300 {
				want = gone
			}
			if context.Cause(c.Signal()) != want {
				t.Fatalf("cause=%v, want %v", context.Cause(c.Signal()), want)
			}
		})
	}
}
