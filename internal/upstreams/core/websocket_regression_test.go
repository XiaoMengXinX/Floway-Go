package core_test

import (
	"context"
	"errors"
	"io"
	"slices"
	"sync"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type scriptedSocket struct {
	core.UpstreamWebSocketService
	httpx.WebSocketConn
	send      func(context.Context) error
	onRead    func()
	frames    []string
	mu        sync.Mutex
	trace     []string
	discarded error
}

func (s *scriptedSocket) log(event string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.trace = append(s.trace, event)
}
func (s *scriptedSocket) check(t *testing.T, want ...string) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Equal(s.trace, want) {
		t.Errorf("trace %q, want %q", s.trace, want)
	}
}

func (s *scriptedSocket) Acquire(context.Context, core.WebSocketRequest) (core.WebSocketHandle, error) {
	return core.WebSocketHandle{Connection: s, Discard: func(reason error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.discarded = reason
		s.trace = append(s.trace, "discard")
	}}, nil
}
func (s *scriptedSocket) SendTextStream(ctx context.Context, _ func(context.Context) (io.ReadCloser, error)) error {
	if s.send != nil {
		return s.send(ctx)
	}
	return nil
}
func (s *scriptedSocket) Read(context.Context) (httpx.Message, error) {
	s.log("read")
	if s.onRead != nil {
		s.onRead()
	}
	if len(s.frames) == 0 {
		return httpx.Message{}, errors.New("unexpected read")
	}
	text := s.frames[0]
	s.frames = s.frames[1:]
	return httpx.Message{Text: text}, nil
}
func (*scriptedSocket) ResponseHeaders() []httpx.HeaderLine { return nil }

func (s *scriptedSocket) RecordResponse(core.ResponseHead) { s.log("head") }
func (s *scriptedSocket) RecordChunk([]byte)               { s.log("chunk") }
func (s *scriptedSocket) Finish()                          { s.log("finish") }
func (s *scriptedSocket) Cancel(error)                     { s.log("cancel") }
func (s *scriptedSocket) Fail(error)                       { s.log("fail") }
func (s *scriptedSocket) Register(core.InterruptHandler) func() {
	s.log("register")
	return func() { s.log("unregister") }
}

func (s *scriptedSocket) run(t *testing.T, ctx context.Context, mode pipeline.AssertionMode) (*pipeline.Host, core.OperationResult) {
	t.Helper()
	send := core.NewSendResponsesWebSocketStage(core.SendResponsesWebSocketOptions{
		SupportsGracefulInterrupt: true,
		Build: func(core.BuildInput) (core.WebSocketMessage, error) {
			return core.WebSocketMessage{Message: jsonx.NewObject()}, nil
		},
		NewControlEventHandler: func(*shared.UpstreamSnapshot) core.ControlEventHandler {
			return func(event *jsonx.Object, _ core.DetachFunc) (bool, error) {
				switch event.Field("type") {
				case "custom":
					s.log("control")
					return true, nil
				case "broken":
					return false, errors.New("control error")
				}
				return false, nil
			}
		},
	})
	p := pipeline.MustCompose(pipeline.PipelineDef{Name: "ws", Spaces: []*pipeline.Space{core.UpstreamSpace, core.OpenAIResponses.Space()},
		Request: core.UpstreamRequest.With(core.OutboundWSConnectionKey.Required()), Response: core.OperationResponseSpec, Stages: []pipeline.Stage{send}})
	req := operationRequest(jsonx.NewObject()).With(core.OutboundWSConnectionKey.Of("k"))
	return runOperation(t, ctx, mode, p, req, &core.UpstreamServices{WebSocket: s, GracefulInterrupt: s, Capture: func(core.CaptureRequest) core.CaptureRecorder { return s }})
}

func TestWebSocketFirstResponse(t *testing.T) {
	const rejection = `{"type":"error","status":401}`
	for _, tc := range []struct {
		name, frame string
		kind        core.FailureKind
		want        []string
	}{
		{"aborted", rejection, core.FailureAborted, []string{"discard", "cancel"}},
		{"send", "", core.FailureTransport, []string{"fail", "discard"}},
		{"invalid", "!", core.FailureTransport, []string{"read", "fail", "discard"}},
		{"401", rejection, core.FailureRaw, []string{"read", "discard", "head", "chunk", "finish"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			stop := errors.New("stop")
			s := &scriptedSocket{frames: []string{tc.frame}}
			switch tc.name {
			case "aborted":
				s.send = func(ctx context.Context) error {
					cancel(stop)
					<-ctx.Done()
					return nil
				}
			case "send":
				s.send = func(context.Context) error { return errors.New("send") }
			}
			_, result := s.run(t, ctx, pipeline.AssertAlways)
			failure := core.OperationErrorOf(result)
			if failure == nil || failure.Kind != tc.kind || (tc.kind == core.FailureAborted && (failure.Cause != stop || s.discarded != stop)) {
				t.Errorf("failure: %+v, discarded: %v", failure, s.discarded)
			}
			s.check(t, tc.want...)
		})
	}
}

func TestWebSocketEmptyEventType(t *testing.T) {
	const (
		empty     = `{"type":""}`
		completed = `{"type":"response.completed","response":{"id":"x","status":"completed","output":[]}}`
		message   = `Malformed upstream OpenAI Responses WebSocket event: missing string "type"`
	)
	t.Run("first", func(t *testing.T) {
		s := &scriptedSocket{frames: []string{empty, completed}}
		_, result := s.run(t, t.Context(), pipeline.AssertAlways)
		failure := core.OperationErrorOf(result)
		var contract *core.ContractError
		if failure == nil || failure.Kind != core.FailureTransport || failure.Head != nil || !errors.As(failure.Cause, &contract) ||
			contract.Message != message || contract.BodySnippet != empty || s.discarded != contract {
			t.Errorf("failure: %+v, discarded: %v", failure, s.discarded)
		}
		s.check(t, "read", "fail", "discard")
	})
	t.Run("mid-stream", func(t *testing.T) {
		s := &scriptedSocket{frames: []string{`{"type":"response.created"}`, empty, completed}}
		host, result := s.run(t, t.Context(), pipeline.AssertAlways)
		reader := openEvents(t, host, result)
		first, ok, err := reader.Next()
		if err != nil || !ok || first.Err != nil || first.Value.Field("type") != "response.created" {
			t.Fatalf("first event: %+v, %v", first, err)
		}
		next, ok, err := reader.Next()
		var parse *common.StreamError
		if err != nil || !ok || !errors.As(next.Err, &parse) || parse.Kind != common.StreamParse || parse.Message != message || parse.Raw != empty {
			t.Errorf("expected parse error, got %+v, %v", next, err)
		}
		if item, ok, err := reader.Next(); ok || err != nil {
			t.Errorf("after parse error: %+v, %v", item, err)
		}
		s.check(t, "read", "head", "chunk", "read", "fail", "discard")
	})
}

func TestWebSocketControlEvents(t *testing.T) {
	const (
		first     = `{"type":"response.created"}`
		created   = `{"type":"response.created","response":{"id":"x"}}`
		control   = `{"type":"custom","response":{"id":"x"}}`
		completed = `{"type":"response.completed","response":{"id":"x","status":"completed","output":[]}}`
	)
	for _, tc := range []struct {
		name         string
		mode         pipeline.AssertionMode
		frames, want []string
	}{
		{"terminal-first", pipeline.AssertAlways, []string{completed}, []string{"read", "head", "chunk", "finish"}},
		{"first-id", pipeline.AssertAlways, []string{created, completed}, []string{"read", "head", "register", "chunk", "read", "chunk", "unregister", "finish"}},
		{"control-id", pipeline.AssertNever, []string{first, control, completed}, []string{"read", "head", "chunk", "read", "register", "control", "read", "chunk", "unregister", "finish"}},
		{"exception", pipeline.AssertAlways, []string{first, `{"type":"broken"}`}, []string{"read", "head", "chunk", "read", "cancel", "discard"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := &scriptedSocket{frames: tc.frames}
			host, result := s.run(t, t.Context(), tc.mode)
			var readErr error
			var types []string
			for item, err := range openEvents(t, host, result).All() {
				if err != nil {
					readErr = err
					break
				}
				if item.Err != nil {
					t.Fatal(item.Err)
				}
				types = append(types, str(item.Value.Field("type")))
			}
			if tc.name == "exception" {
				if readErr == nil || readErr.Error() != "control error" {
					t.Errorf("read: %v", readErr)
				}
			} else if readErr != nil || !slices.Contains(types, "response.completed") || slices.Contains(types, "custom") {
				t.Errorf("events %v: %v", types, readErr)
			}
			s.check(t, tc.want...)
		})
	}
}

func TestWebSocketFirstFrameDuringCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := &scriptedSocket{frames: []string{`{"type":"error","status":429}`}}
	s.send = func(ctx context.Context) error { s.onRead = func() { cancel(); <-ctx.Done() }; return nil }
	_, result := s.run(t, ctx, pipeline.AssertAlways)
	if failure := core.OperationErrorOf(result); failure == nil || failure.Kind != core.FailureRaw {
		t.Fatalf("first frame: %+v", failure)
	}
}
