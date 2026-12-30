package core

import (
	"context"
	"errors"
	"io"
	"iter"
	"strconv"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const missingEventType = malformedFrame + `event: missing string "type"`

// WebSocketMessage is a request to be sent over a WebSocket.
type WebSocketMessage struct {
	URL     string
	Headers pipeline.Headers // for the handshake, if there is one
	Message *jsonx.Object
	// Control handles events using the services of this request.
	Control ControlEventHandler
}

// ControlEventHandler examines an event that is not part of the protocol. It
// returns true if the event must not be passed on.
type ControlEventHandler func(event *jsonx.Object, detach DetachFunc) (consumed bool, err error)

// SendResponsesWebSocketOptions customizes [NewSendResponsesWebSocketStage].
type SendResponsesWebSocketOptions struct {
	Name    string
	NameSet bool          // Keep an explicitly empty name.
	Needs   pipeline.Spec // more keys for Build
	// Build returns what to send. The input has no Action.
	Build func(BuildInput) (WebSocketMessage, error)
	// MaxMessageBytes, if set, returns the limit that the upstream has declared
	// in the headers of the handshake. ok is false if there is none.
	MaxMessageBytes func(handshake []httpx.HeaderLine) (limit int64, ok bool)
	// NewControlEventHandler, if set, is called for each request and may return
	// nil.
	NewControlEventHandler func(upstream *shared.UpstreamSnapshot) ControlEventHandler
	// SupportsGracefulInterrupt says that the upstream understands
	// response.interrupt.
	SupportsGracefulInterrupt bool
}

// NewSendResponsesWebSocketStage returns the tail of a pipeline that sends OpenAI
// Responses requests over the WebSocket of the client's connection.
//
// The connection can be used again only if the body of the response is read to
// its end, not just to the terminal event.
func NewSendResponsesWebSocketStage(options SendResponsesWebSocketOptions) *pipeline.Terminal {
	return pipeline.MustTerminal(sendWSDef(options))
}

func sendWSDef(options SendResponsesWebSocketOptions) pipeline.TerminalDef {
	if !options.NameSet && options.Name == "" {
		options.Name = "upstream:openai-responses:send-ws"
	}
	return pipeline.TerminalDef{
		Name:     options.Name,
		Request:  UpstreamRequest.With(OutboundHTTPHeaders.Optional(), OutboundWSConnectionKey.Required()).With(options.Needs...),
		Response: pipeline.Spec{Response.Required(), DialStartedAt.Optional()},
		Execute: func(ctx context.Context, req pipeline.Record, scope *pipeline.StageScope) (pipeline.Record, error) {
			if ctx.Err() != nil {
				return pipeline.NewRecord(Response.Of(AbortedErrorResult(ctx, nil))), nil
			}
			services := ServicesOf(scope)
			if services.WebSocket == nil {
				return pipeline.Record{}, errors.New(`Stage "` + options.Name + `" requires UpstreamServices.ws`)
			}
			input := BuildInput{
				Upstream: Upstream.Get(req), Model: RequestModel.Get(req), Payload: Payload.Get(req), Extra: req.Project(options.Needs),
			}
			input.Headers, _ = OutboundHTTPHeaders.Lookup(req)
			built, err := options.Build(input)
			if err != nil {
				return pipeline.Record{}, err
			}
			exchange := &responsesExchange{ctx: ctx, scope: scope, options: options, services: services, upstream: input.Upstream}
			if built.Control != nil {
				exchange.control = built.Control
			} else if options.NewControlEventHandler != nil {
				exchange.control = options.NewControlEventHandler(input.Upstream)
			}
			message, err := jsonx.NewReplayableBody(built.Message, services.FileStore)
			if err != nil {
				return pipeline.Record{}, err
			}
			exchange.request = beginCapture(ctx, services.Capture, CaptureRequest{
				UpstreamID: input.Upstream.ID, URL: built.URL, Method: "WS", Headers: built.Headers,
			}, message)
			dialStartedAt := time.Now()
			result, err := exchange.run(WebSocketRequest{
				Upstream: input.Upstream, Op: OpenAIResponses, ConnectionKey: OutboundWSConnectionKey.Get(req),
				URL: built.URL, Headers: built.Headers,
			})
			if err != nil {
				return pipeline.Record{}, err
			}
			return pipeline.NewRecord(Response.Of(result), DialStartedAt.Of(dialStartedAt)), nil
		},
	}
}

// responsesExchange is one request over a WebSocket.
type responsesExchange struct {
	ctx      context.Context
	scope    *pipeline.StageScope
	options  SendResponsesWebSocketOptions
	services *UpstreamServices
	upstream *shared.UpstreamSnapshot
	control  ControlEventHandler // may be nil
	request  *capturedRequest
	socket   WebSocketHandle
}

func (x *responsesExchange) run(target WebSocketRequest) (result OperationResult, err error) {
	socket, err := x.services.WebSocket.Acquire(x.ctx, target)
	if err != nil {
		return x.dialFailure(err)
	}
	x.socket = socket
	if x.options.MaxMessageBytes != nil {
		limit, ok := x.options.MaxMessageBytes(socket.Connection.ResponseHeaders())
		if length := x.request.body.ContentLength(); ok && length > limit {
			err := &WebSocketMessageTooLargeError{length, limit}
			x.request.fail(err)
			return TransportErrorResult(err, nil), nil
		}
	}
	if x.ctx.Err() != nil {
		return x.abortedBeforeResponse(), nil
	}
	if retention := x.services.AttemptRetention; retention != nil {
		retention.Arm()
		defer func() {
			if err != nil || result.Value.Body == nil {
				retention.Disarm()
			}
		}()
	}
	if err := socket.Connection.SendTextStream(x.ctx, x.request.body.Open); err != nil {
		return x.sendFailure(err)
	}
	return x.awaitResponse()
}

func (x *responsesExchange) dialFailure(err error) (OperationResult, error) {
	if x.ctx.Err() != nil {
		return x.abortedBeforeResponse(), nil
	}
	var rejection *httpx.UpgradeRejectedError
	if errors.As(err, &rejection) {
		head := responseHead(rejection.Status, rejection.Headers)
		x.request.completeWithoutUpload(head, rejection.Body)
		if rejection.Status != 401 && rejection.Status != 429 {
			return TransportErrorResult(err, nil), nil
		}
		contentType, _, err := head.Headers.Get("content-type")
		if err != nil {
			return OperationResult{}, err
		}
		return DecodeProtocolErrorBody(OpenAIResponses, head, ParseBufferedBody(rejection.Body, contentType)), nil
	}
	x.request.fail(err)
	if httpx.IsFailoverTransportError(err) {
		return TransportErrorResult(err, nil), nil
	}
	return OperationResult{}, err
}

func (x *responsesExchange) sendFailure(err error) (OperationResult, error) {
	if x.ctx.Err() != nil {
		x.socket.Discard(abortCause(x.ctx))
		return x.abortedBeforeResponse(), nil
	}
	if sourceErr := httpx.FindBodySourceError(err); sourceErr != nil {
		x.request.failBodySource(sourceErr)
		x.socket.Discard(sourceErr)
		return OperationResult{}, sourceErr
	}
	x.request.fail(err)
	x.socket.Discard(err)
	return x.connectionFailure(err), nil
}

func (x *responsesExchange) abortedBeforeResponse() OperationResult {
	x.request.abort(abortCause(x.ctx))
	return AbortedErrorResult(x.ctx, nil)
}

// connectionFailure blames a reused connection for having gone stale.
func (x *responsesExchange) connectionFailure(err error) OperationResult {
	if x.socket.Reused {
		return TransportErrorResult(&WebSocketStaleConnectionError{err.Error(), err}, nil)
	}
	return TransportErrorResult(thrownAsError(err), nil)
}

// discardOnAbort discards the connection as soon as ctx ends, which makes a Read
// return. release must be called; it waits for a discard in progress.
func (x *responsesExchange) discardOnAbort(ctx context.Context, before func()) (release func()) {
	discarded := make(chan struct{})
	discard := func() {
		defer close(discarded)
		before()
		x.socket.Discard(httpx.AbortReason(ctx))
	}
	stop := context.AfterFunc(ctx, discard)
	return sync.OnceFunc(func() {
		if !stop() {
			<-discarded
		} else if ctx.Err() != nil {
			discard()
		}
	})
}

// read returns the next message. It waits for as long as the connection is open.
func (x *responsesExchange) read() (httpx.Message, error) {
	return x.socket.Connection.Read(context.WithoutCancel(x.ctx))
}

// awaitResponse reads until the first event of the response, or what comes
// instead of one.
func (x *responsesExchange) awaitResponse() (OperationResult, error) {
	release := x.discardOnAbort(x.ctx, func() {})
	defer release()
	for {
		if x.ctx.Err() != nil {
			release()
			return x.abortedBeforeResponse(), nil
		}
		message, err := x.read()
		if err == io.EOF {
			return x.endBeforeResponse(release), nil
		}
		if err != nil && x.ctx.Err() != nil {
			release()
			return x.abortedBeforeResponse(), nil
		}
		if err != nil {
			release()
			x.request.fail(err)
			x.socket.Discard(err)
			return x.connectionFailure(err), nil
		}
		if message.Binary {
			return x.violation("Upstream WebSocket emitted unexpected binary frame before first response event", "<binary>"), nil
		}
		event, frameErr := parseJSONObjectFrame(message.Text)
		if frameErr != nil {
			return x.violation(frameErr.message, jsonx.Slice(message.Text, 0, SnippetChars)), nil
		}
		eventType, _ := event.String("type")
		if eventType == "ping" {
			continue
		}
		if eventType == "error" {
			head := errorFrameHead(event)
			if head.Status == 401 {
				x.socket.Discard(CloseReason("upstream websocket returned 401"))
			}
			x.request.completeWithoutUpload(head, []byte(message.Text))
			return DecodeProtocolErrorBody(OpenAIResponses, head, common.BufferedHTTPBody{Kind: common.BodyJSON, Value: event}), nil
		}
		consumed, err := x.handleControlEvent(x.scope, event)
		if err != nil {
			x.socket.Discard(err)
			return OperationResult{}, err
		}
		if consumed {
			continue
		}
		if !openairesponses.IsStreamEvent(event) {
			return x.violation(missingEventType, jsonx.Slice(message.Text, 0, SnippetChars)), nil
		}
		head := ResponseHead{Status: 200, Headers: pipeline.Headers{}}
		if !x.socket.Reused {
			head.Headers = firstTurnHeaders(x.socket.Connection.ResponseHeaders())
		}
		body, err := x.eventStream(openairesponses.ParsedEvent{Event: event, Raw: message.Text}, x.request.responseStarted(head))
		return OperationOK(head, body), err
	}
}

func (x *responsesExchange) handleControlEvent(scope *pipeline.StageScope, event *jsonx.Object) (consumed bool, err error) {
	if x.control == nil {
		return false, nil
	}
	return x.control(event, DetachFrom(scope))
}

func (x *responsesExchange) endBeforeResponse(release func()) OperationResult {
	message := "Upstream WebSocket closed before first response event" + x.closeSuffix()
	release()
	x.socket.Discard(CloseReason("upstream websocket closed before first response event"))
	if x.ctx.Err() != nil {
		return x.abortedBeforeResponse()
	}
	var err error = httpx.NewTransportError(errors.New(message))
	if x.socket.Reused {
		err = &WebSocketStaleConnectionError{Message: message}
	}
	x.request.fail(err)
	return TransportErrorResult(err, nil)
}

// violation gives up a connection on which the upstream does not follow the
// protocol.
func (x *responsesExchange) violation(message, snippet string) OperationResult {
	err := websocketContractError(message, snippet)
	x.request.fail(err)
	x.socket.Discard(err)
	return TransportErrorResult(err, nil)
}

func websocketContractError(message, snippet string) *ContractError {
	contentType := "application/json"
	return &ContractError{Message: message, Status: 200, ContentType: &contentType, BodySnippet: snippet, Headers: pipeline.Headers{}}
}

func (x *responsesExchange) closeSuffix() string {
	info, ok := x.socket.Connection.CloseInfo()
	if !ok {
		return ""
	}
	suffix := " (code " + strconv.Itoa(info.Code)
	if info.Reason != "" {
		suffix += ": " + info.Reason
	}
	return suffix + ")"
}

// eventStream returns the events of a response of which the first one has been
// read.
func (x *responsesExchange) eventStream(first openairesponses.ParsedEvent, recorder CaptureRecorder) (pipeline.Stream[*jsonx.Object], error) {
	return pipeline.NewStream(x.scope, pipeline.StreamOptions{
		OnDisposeUnopened: func() func() error {
			reason := abortCause(x.ctx)
			if reason == nil {
				reason = CloseReason("unopened websocket response disposed")
			}
			recorder.Cancel(reason)
			return func() error {
				x.socket.Discard(reason)
				return nil
			}
		},
	}, func(ctx context.Context, scope *pipeline.StageScope, yield pipeline.Yield[*jsonx.Object]) error {
		if ctx.Err() != nil {
			recorder.Cancel(abortCause(ctx))
			x.socket.Discard(abortCause(ctx))
			yield.Err(common.AbortedStreamError(ctx))
			return nil
		}
		s := &responseStream{responsesExchange: x, ctx: ctx, scope: scope, recorder: recorder}
		release := x.discardOnAbort(ctx, s.unregisterInterrupt)
		defer func() {
			release()
			if reason := s.finish(); reason != nil {
				x.socket.Discard(reason)
			}
		}()
		return yieldDecoded(yield, openairesponses.NormalizeStream(ctx, s.events(first, release)))
	})
}

// responseStream is the state of a response in progress. Interrupts arrive on
// goroutines of their own.
type responseStream struct {
	*responsesExchange
	ctx        context.Context
	scope      *pipeline.StageScope
	recorder   CaptureRecorder
	responseID string // set when the interrupt handler is registered

	mu            sync.Mutex
	unregister    func()
	ended         bool // no interrupt can be sent any more
	awaitingAck   bool
	callbacks     *InterruptCallbacks
	unexpectedAck bool
	terminal      bool // the regular end
	failed        bool // the upstream has sent an error event
}

// finish returns why the connection cannot be used again, or nil if it can.
func (s *responseStream) finish() error {
	s.unregisterInterrupt()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ended = true
	switch {
	case s.terminal && !s.awaitingAck && !s.unexpectedAck:
		return nil
	case s.ctx.Err() != nil:
		return abortCause(s.ctx)
	case s.failed:
		return CloseReason("upstream emitted mid-stream error event")
	case s.awaitingAck:
		return CloseReason("terminal event arrived with unacknowledged response.interrupt in flight")
	case s.unexpectedAck:
		return CloseReason("upstream emitted unexpected response.interrupt acknowledgement")
	}
	return CloseReason("stream terminated before terminal event")
}

// events returns the events as received. release waits for the discard that an
// abort causes.
func (s *responseStream) events(first openairesponses.ParsedEvent, release func()) iter.Seq2[openairesponses.ParsedEvent, error] {
	return func(yield func(openairesponses.ParsedEvent, error) bool) {
		fail := func(cause error, failure *common.StreamError) {
			if s.ctx.Err() != nil {
				release()
				s.recorder.Cancel(abortCause(s.ctx))
				failure = common.AbortedStreamError(s.ctx)
			} else {
				s.recorder.Fail(cause)
			}
			yield(openairesponses.ParsedEvent{}, failure)
		}
		if !openairesponses.IsTerminalEvent(first.Event) {
			s.offerInterrupt(upstreamResponseID(first.Event))
		}
		if !s.deliver(first, yield) {
			return
		}
		for {
			if s.ctx.Err() != nil {
				fail(nil, nil)
				return
			}
			message, err := s.read()
			if err == io.EOF {
				err = httpx.NewTransportError(errors.New("Upstream WebSocket closed before terminal event" + s.closeSuffix()))
			}
			if err != nil {
				fail(err, transportStreamFailure(thrownAsError(err)))
				return
			}
			if message.Binary {
				err := websocketContractError("Upstream WebSocket emitted unexpected binary frame", "<binary>")
				fail(err, transportStreamFailure(err))
				return
			}
			event, frameErr := parseJSONObjectFrame(message.Text)
			if frameErr != nil {
				fail(errors.New(frameErr.message), &common.StreamError{
					Kind: common.StreamParse, Message: frameErr.message, Raw: message.Text, Cause: frameErr.cause,
				})
				return
			}
			eventType, _ := event.String("type")
			switch eventType {
			case "ping":
				continue
			case "response.interrupt.accepted", "response.interrupt.failed":
				s.record(message.Text)
				s.acknowledged(event, eventType == "response.interrupt.accepted")
				if s.ctx.Err() != nil {
					fail(nil, nil)
					return
				}
				continue
			}
			s.offerInterrupt(upstreamResponseID(event))
			consumed, err := s.handleControlEvent(s.scope, event)
			if err != nil {
				s.recorder.Cancel(abortCause(s.ctx))
				yield(openairesponses.ParsedEvent{}, err)
				return
			}
			if consumed {
				continue
			}
			if !openairesponses.IsStreamEvent(event) {
				fail(errors.New(missingEventType), &common.StreamError{Kind: common.StreamParse, Message: missingEventType, Raw: message.Text})
				return
			}
			if !s.deliver(openairesponses.ParsedEvent{Event: event, Raw: message.Text}, yield) {
				return
			}
		}
	}
}

// deliver passes on an event and returns whether to go on.
func (s *responseStream) deliver(event openairesponses.ParsedEvent, yield func(openairesponses.ParsedEvent, error) bool) bool {
	s.record(event.Raw)
	eventType, _ := event.Event.String("type")
	terminal, failed := openairesponses.IsTerminalEvent(event.Event), eventType == "error"
	if !terminal && !failed {
		return yield(event, nil)
	}
	s.unregisterInterrupt()
	s.mu.Lock()
	s.ended, s.terminal, s.failed, s.callbacks = true, terminal, failed, nil
	s.mu.Unlock()
	s.recorder.Finish()
	yield(event, nil)
	return false
}

func (s *responseStream) record(text string) { s.recorder.RecordChunk([]byte(text + "\n")) }

func transportStreamFailure(err error) *common.StreamError {
	return common.TransportStreamError(&TransportFailure{Kind: FailureTransport, Cause: err})
}

// offerInterrupt registers the interrupt handler once the ID of the response is
// known.
func (s *responseStream) offerInterrupt(responseID string) {
	if s.responseID != "" || responseID == "" || !s.options.SupportsGracefulInterrupt || s.services.GracefulInterrupt == nil {
		return
	}
	s.responseID = responseID
	unregister := s.services.GracefulInterrupt.Register(s.interrupt)
	s.mu.Lock()
	s.unregister = unregister
	s.mu.Unlock()
	if s.ctx.Err() != nil {
		s.unregisterInterrupt()
	}
}

func (s *responseStream) unregisterInterrupt() {
	s.mu.Lock()
	unregister := s.unregister
	s.unregister = nil
	s.mu.Unlock()
	if unregister != nil {
		unregister()
	}
}

func (s *responseStream) interrupt(callbacks InterruptCallbacks) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	s.awaitingAck, s.callbacks = true, &callbacks
	frame := common.JSONText(jsonx.NewObject(
		jsonx.M("type", "response.interrupt"), jsonx.M("response_id", s.responseID), jsonx.M("mode", "discard_partial_items"),
	))
	go func() {
		if s.socket.Connection.SendText(s.ctx, frame) == nil {
			return
		}
		s.mu.Lock()
		rejected := s.callbacks != nil && !s.ended && s.ctx.Err() == nil
		if rejected {
			s.awaitingAck, s.callbacks = false, nil
		}
		s.mu.Unlock()
		if rejected {
			callbacks.OnRejected()
		}
	}()
}

// acknowledged handles the answer to an interrupt. The callbacks may end ctx.
func (s *responseStream) acknowledged(event *jsonx.Object, accepted bool) {
	s.mu.Lock()
	callbacks := s.callbacks
	s.callbacks = nil
	id, _ := event.String("response_id")
	matches := callbacks != nil && id == s.responseID
	if matches {
		s.awaitingAck = false
	} else {
		s.unexpectedAck = true
	}
	s.mu.Unlock()
	switch {
	case callbacks == nil:
	case matches && accepted:
		callbacks.OnAccepted()
	default:
		callbacks.OnRejected()
	}
}
