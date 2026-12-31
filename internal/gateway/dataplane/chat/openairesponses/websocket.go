package openairesponses

import (
	"context"
	"runtime/debug"
	"sync"
	"time"

	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	api "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

var warmupStage = p.MustStep(p.StepDef{Name: wsName + ":answer-websocket-warmup", Request: p.Edge{Needs: core.UpstreamRequest}, ShortCircuit: c.GatewayCoreResponse,
	Execute: func(_ context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
		if core.ObjectPayload.Get(req).Field("generate") != false {
			return s.Next(req).Wait()
		}
		model := core.RequestModel.Get(req)
		if err := c.EmitUsageEntries(s, []c.UsageEntry{c.RequestOnlyUsageEntry(c.MeteredIdentity(core.Upstream.Get(req), model))}); err != nil {
			return p.Record{}, err
		}
		usage := j.NewObject(j.M("input_tokens", j.Int(0)), j.M("output_tokens", j.Int(0)), j.M("total_tokens", j.Int(0)))
		result := j.NewObject(j.M("id", ""), j.M("object", "response"), j.M("model", model.Field("id")), j.M("status", "completed"), j.M("output", j.NewArray()), j.M("error", nil), j.M("incomplete_details", nil), j.M("usage", usage))
		stream, err := syntheticStream(&s.StageScope, result, "")
		if err != nil {
			return p.Record{}, err
		}
		return p.NewRecord(core.Response.Of(core.OperationOK(core.ResponseHead{Status: 200}, stream))), nil
	}})

func NewWebSocketPipeline(turn func() *p.Compiled) *p.Pipeline {
	return p.MustCompose(p.PipelineDef{Name: wsName, Spaces: []*p.Space{c.GatewayWebSocketSpace}, Request: c.InboundWSRequest, Response: c.InboundWSResponse, Stages: []p.Stage{websocketSessionStage(turn)}})
}

type wsSession struct {
	ws        c.WebSocketSessionContext
	services  *c.GatewayWebSocketServices
	compiled  func() *p.Compiled
	memory    *sessionMemory
	turns     *c.AsyncMessageQueue[httpx.Message]
	mu        sync.Mutex
	active    *activeTurn
	completed map[string]bool
	closed    bool
	tasks     sync.WaitGroup
}
type activeTurn struct {
	id                             string
	created, interrupted, terminal bool
	interrupts                     chan *string
	cancelCall                     func()
}

func websocketSessionStage(turn func() *p.Compiled) *p.Terminal {
	return c.NewWebSocketSessionStage(c.WebSocketSessionOptions{Name: wsName + ":session", Headers: p.Headers{p.Plain(reasoningHeader, reasoningValue)},
		CreateSession: func(ws c.WebSocketSessionContext) (c.WebSocketSessionHandler, error) {
			session := &wsSession{ws: ws, services: p.ServicesOf[*c.GatewayWebSocketServices](ws.Scope), compiled: turn, memory: newSessionMemory(), turns: c.NewAsyncMessageQueue[httpx.Message](), completed: map[string]bool{}}
			session.tasks.Go(session.runQueue)
			return c.WebSocketSessionHandler{OnMessage: session.onMessage, OnClose: session.close}, nil
		}})
}
func (s *wsSession) onMessage(m httpx.Message) error {
	control := interruptMessage(m)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	if control != nil {
		s.tasks.Go(func() { s.handle(func() error { return s.interrupt(control) }) })
	} else {
		s.turns.Push(m)
	}
	return nil
}
func (s *wsSession) close() error {
	s.mu.Lock()
	s.closed = true
	var cancel func()
	if s.ws.Scope.Context().Err() != nil {
		s.turns.Abort()
		if s.active != nil {
			cancel = s.active.cancelCall
		}
	} else {
		s.turns.Close()
	}
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.tasks.Wait()
	return nil
}
func (s *wsSession) handle(fn func() error) {
	var err error
	defer func() {
		if cause := recover(); cause != nil {
			err = &p.PanicError{Value: cause, Stack: debug.Stack()}
		}
		if err != nil && s.ws.Scope.Context().Err() == nil {
			_ = emitError(s.ws, 500, serverErrorEnvelope(err), nil, nil, nil)
		}
	}()
	err = fn()
}
func (s *wsSession) runQueue() {
	for {
		step := <-s.turns.Shift()
		if step.Done {
			return
		}
		if s.ws.Scope.Context().Err() != nil {
			step.Value = httpx.Message{}
			continue
		}
		a := &activeTurn{id: CreateResponseID(), interrupts: make(chan *string, 1)}
		s.mu.Lock()
		s.active = a
		s.mu.Unlock()
		s.handle(func() error { return (&wsTurn{wsSession: s, activeTurn: a}).run(&step.Value) })
		step.Value = httpx.Message{}
		s.mu.Lock()
		s.active = nil
		if a.terminal {
			s.completed[a.id] = true
		}
		s.mu.Unlock()
	}
}
func (s *wsSession) authenticate(eventID *string) (*c.GatewayAuth, error) {
	auth, failure, err := s.services.Reauthenticate(s.ws.Scope.Context())
	if err != nil {
		return nil, err
	}
	if failure != nil {
		return nil, emitError(s.ws, failure.Status, wsFailure("authentication_error", failure.Reason, failure.Message), eventID, nil, nil)
	}
	return auth, nil
}
func (s *wsSession) interrupt(o *j.Object) error {
	eventID := extractEventID(o)
	auth, err := s.authenticate(eventID)
	if err != nil || auth == nil {
		return err
	}
	invalid := func(code, message string) error {
		return emitError(s.ws, 400, wsFailure("invalid_request_error", code, message), eventID, nil, nil)
	}
	id := str(o, "response_id")
	if id == "" || o.Field("mode") != "discard_partial_items" {
		return invalid("invalid_request_error", "response.interrupt requires response_id and mode='discard_partial_items'.")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.active
	if s.completed[id] || a != nil && a.id == id && (a.terminal || a.interrupted) {
		return nil
	}
	if a == nil || a.id != id || !a.created {
		return invalid("response_not_found", "The response to interrupt is not active on this connection.")
	}
	a.interrupted = true
	a.interrupts <- eventID
	return nil
}

type wsTurn struct {
	*wsSession
	*activeTurn
	frame      createFrame
	status     *int
	auth       *c.GatewayAuth
	controller core.GracefulInterruptController
	dump       *dump.DumpAccumulator
	host       *p.Host
	disconnect context.CancelCauseFunc
	gateway    *c.GatewayServices
	call       *p.Call
	reader     *p.Reader[*j.Object]
	cancelOnce sync.Once
	sources    resourceSources
	committer  *committer
}

func (t *wsTurn) evict() {
	if id, ok := t.frame.payload.String("previous_response_id"); ok {
		t.memory.evictSnapshot(t.auth.APIKey.ID, id)
	}
}
func (t *wsTurn) fail(status int, details *j.Object, retry *string) error {
	t.evict()
	return emitError(t.ws, status, details, t.frame.eventID, t.dump, retry)
}
func (m *sessionMemory) referencedBlobFileKeys() map[string]bool {
	keys := map[string]bool{}
	for _, row := range m.items {
		c.CollectBlobFileKeys(row.Payload.Field("item"), keys)
	}
	return keys
}
func (t *wsTurn) cancel() { t.cancelOnce.Do(func() { _ = t.host.Cancel(t.call) }) }
func (t *wsTurn) teardown() {
	t.cancel()
	if t.reader != nil {
		_ = t.reader.Discard()
		t.reader = nil
	}
}
func (t *wsTurn) run(message *httpx.Message) (err error) {
	auth, err := t.authenticate(nil)
	if err != nil || auth == nil {
		return err
	}
	t.auth = auth
	started := time.Now()
	parent := t.services.ClientSignal
	if parent == nil {
		parent = t.ws.Scope.Context()
	}
	ctx, disconnect := context.WithCancelCause(parent)
	t.disconnect = disconnect
	defer disconnect(nil)
	t.host = p.NewHost(ctx, p.HostOptions{})
	var turn c.JSONTurn
	defer func() {
		t.host.Close()
		if turn.Finish != nil {
			turn.Finish(t.status, t.memory.referencedBlobFileKeys)
		}
	}()
	defer func() {
		if cause := recover(); cause != nil {
			err = &p.PanicError{Value: cause, Stack: debug.Stack()}
		}
		if err != nil {
			if t.ws.Scope.Context().Err() != nil {
				err = nil
				return
			}
			t.status = new(c.PanicHTTPStatus(err))
			cause := err
			err = t.fail(*t.status, serverErrorEnvelope(cause), nil)
			if t.dump != nil {
				if e := t.dump.Failed(cause); e != nil {
					err = e
				}
			}
		}
	}()
	turn, err = t.services.BeginJSONTurn(c.TurnOptions{Host: t.host, Auth: auth, Message: *message, Schema: api.PayloadSpillSchema, StartedAt: started, GracefulInterrupt: &t.controller})
	*message = httpx.Message{}
	if err != nil {
		if turn.Services != nil {
			t.dump = turn.Services.Dump
		}
		return err
	}
	t.frame = validateCreateFrame(turn.Value, turn.ParseError)
	turn.Value = nil
	if turn.ParseError != nil {
		return emitError(t.ws, 400, t.frame.failure, nil, nil, nil)
	}
	if t.frame.failure != nil {
		return emitError(t.ws, 400, t.frame.failure, t.frame.eventID, nil, nil)
	}
	t.gateway = turn.Services
	turn.Services.ClientSignal = ctx
	t.dump = turn.Services.Dump
	return t.execute(turn.Services, started, turn.HasExpiredBlobs)
}
func (t *wsTurn) execute(services *c.GatewayServices, started time.Time, expired func(j.Value) bool) error {
	ctx := t.ws.Scope.Context()
	input, failure, err := resolveSessionInput(ctx, t.frame.payload, services, t.memory)
	if err != nil {
		return err
	}
	if failure != nil {
		err = t.fail(failure.status, normalizeErrorBody(failure.details, failure.status), nil)
		t.status = &failure.status
		return err
	}
	if expired(input.payload.Field("input")) {
		if t.dump != nil {
			t.dump.Error("gateway")
		}
		t.status = new(400)
		err = t.fail(400, wsFailure("invalid_request_error", "websocket_connection_limit_reached", "Responses websocket connection limit reached. Create a new websocket connection to continue."), nil)
		t.ws.Close()
		return err
	}
	t.committer = newCommitter(input.store, t.id)
	defaults, err := extractDefaults(ctx, t.frame.payload, services.FileStore)
	if err != nil {
		return err
	}
	t.sources = resourceSources{defaults, started.Unix(), input.store.writesDurableState()}
	req := p.NewRecord(core.InboundHTTPHeaders.Of(t.ws.Headers), c.ModelID.Of(t.frame.model), core.ObjectPayload.Of(input.payload), core.Action.Of(core.ActionGenerate))
	t.call = t.host.Run(t.compiled(), req, services)
	t.mu.Lock()
	t.cancelCall = t.cancel
	t.mu.Unlock()
	defer t.teardown()
	select {
	case <-ctx.Done():
		return nil
	case <-t.call.Done():
	}
	res, err := t.call.Wait()
	if err != nil {
		return err
	}
	r := core.Response.Get(res)
	if !r.OK() {
		t.cancel()
		e := core.OperationErrorOf(r)
		switch e.Kind {
		case core.FailureAborted:
			return nil
		case core.FailureTransport:
			return e.Cause
		}
		var retry *string
		if value, ok, err := e.Head.Headers.Get("retry-after"); err != nil {
			return err
		} else if ok {
			retry = &value
		}
		err = t.fail(e.Head.Status, normalizeErrorBody(operationErrorPayload(e), e.Head.Status), retry)
		t.status = &e.Head.Status
		return err
	}
	stream, _ := p.AsStream[*j.Object](r.Value.Body)
	t.reader, err = stream.Open(t.host)
	if err != nil {
		return err
	}
	t.deliver()
	return nil
}
