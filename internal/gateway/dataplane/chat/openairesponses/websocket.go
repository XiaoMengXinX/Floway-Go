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
	control := parseInterrupt(c.WebSocketMessageText(m))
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
	s.turns.Close()
	s.mu.Unlock()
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
			continue
		}
		a := &activeTurn{id: CreateResponseID(), interrupts: make(chan *string, 1)}
		s.mu.Lock()
		s.active = a
		s.mu.Unlock()
		s.handle(func() error { return (&wsTurn{wsSession: s, activeTurn: a}).run(step.Value) })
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
	auth       *c.GatewayAuth
	controller core.GracefulInterruptController
	dump       *dump.DumpAccumulator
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
func (t *wsTurn) persist(status int) {
	if t.dump != nil {
		t.services.PersistTurnDump(t.dump, status, nil)
	}
}
func (t *wsTurn) cancel() { t.cancelOnce.Do(func() { _ = t.ws.Scope.Cancel(t.call) }) }
func (t *wsTurn) teardown() {
	t.cancel()
	if t.reader != nil {
		_ = t.reader.Discard()
	}
}
func (t *wsTurn) run(m httpx.Message) error {
	bytes := c.WebSocketMessageBytes(m)
	auth, err := t.authenticate(nil)
	if err != nil || auth == nil {
		return err
	}
	t.auth = auth
	t.frame = parseCreateFrame(c.WebSocketMessageText(m))
	if t.frame.failure != nil {
		return t.fail(400, t.frame.failure, nil)
	}
	started := time.Now()
	services := t.services.CreateTurnServices(c.TurnOptions{Auth: auth, RequestBytes: bytes, StartedAt: started, GracefulInterrupt: &t.controller})
	t.dump = services.Dump
	if err = t.execute(services, started); err != nil && t.ws.Scope.Context().Err() == nil {
		status := c.PanicHTTPStatus(err)
		if sendErr := t.fail(status, serverErrorEnvelope(err), nil); sendErr != nil {
			return sendErr
		}
		if t.dump != nil {
			if e := t.dump.Failed(err); e != nil {
				return e
			}
		}
		t.persist(status)
	}
	return nil
}
func (t *wsTurn) execute(services *c.GatewayServices, started time.Time) error {
	ctx := t.ws.Scope.Context()
	input, failure, err := resolveSessionInput(ctx, t.frame.payload, services, t.memory)
	if err != nil {
		return err
	}
	if failure != nil {
		err = t.fail(failure.status, normalizeErrorBody(failure.details, failure.status), nil)
		t.persist(failure.status)
		return err
	}
	t.committer = newCommitter(input.store, t.id)
	defaults, err := extractDefaults(ctx, t.frame.payload, services.FileStore)
	if err != nil {
		return err
	}
	t.sources = resourceSources{defaults, started.Unix(), input.store.writesDurableState()}
	req := p.NewRecord(core.InboundHTTPHeaders.Of(t.ws.Headers), c.ModelID.Of(t.frame.model), core.ObjectPayload.Of(input.payload), core.Action.Of(core.ActionGenerate))
	t.call = t.ws.Scope.Run(t.compiled(), req, services)
	select {
	case <-ctx.Done():
		t.teardown()
		return nil
	case <-t.call.Done():
	}
	res, err := t.call.Wait()
	if err != nil {
		t.teardown()
		return err
	}
	r := core.Response.Get(res)
	if !r.OK() {
		t.teardown()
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
		t.persist(e.Head.Status)
		return err
	}
	stream, _ := p.AsStream[*j.Object](r.Value.Body)
	t.reader, err = stream.Open(t.ws.Scope)
	if err != nil {
		return err
	}
	t.deliver()
	return nil
}
