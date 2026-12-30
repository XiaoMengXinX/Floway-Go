package openairesponses

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

var hostedSubRequestResolver func(core.ProtocolOp) (*p.Compiled, error)

// SetHostedSubRequestResolver connects hosted tools to the current compiled graph.
func SetHostedSubRequestResolver(resolve func(core.ProtocolOp) (*p.Compiled, error)) {
	hostedSubRequestResolver = resolve
}

var RunHostedToolsStage = p.MustStep(p.StepDef{
	Name:         baseName + ":run-hosted-tools",
	Request:      p.Edge{Needs: p.Spec{core.RequestModel.Required(), core.Payload.Required(), core.Action.Required()}, Provides: p.Spec{core.Payload.Required()}},
	Response:     responseEdge,
	ShortCircuit: compactSlots(),
	Execute: func(ctx context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		prepared, problem, err := prepareHostedToolsRequest(ctx, req, p.ServicesOf[*common.GatewayServices](scope))
		if err != nil {
			return p.Record{}, err
		}
		if problem != nil {
			return p.NewRecord(core.Response.Of(InputError(problem))), nil
		}
		if prepared == nil {
			return scope.Next(req).Wait()
		}
		req = req.With(core.Payload.Of(prepared.payload))
		first := scope.Next(req)
		res, err := first.Wait()
		if err != nil || core.Action.Get(req) == core.ActionCompact || len(prepared.dispatchers) == 0 {
			return res, err
		}
		response := core.Response.Get(res)
		if !response.OK() {
			return res, nil
		}
		stream, err := p.NewStream(scope, p.StreamOptions{MoveCalls: []*p.Call{first}}, func(ctx context.Context, producer *p.StepScope, yield p.Yield[*j.Object]) error {
			ctx, cancel := context.WithCancel(ctx)
			loop := &hostedLoop{hostedRequest: prepared, ctx: ctx, scope: producer, yield: yield, merge: createMergeState(), calls: make(map[*p.Call]func())}
			defer func() { cancel(); loop.releaseAll(); loop.workers.Wait() }()
			return loop.run(req, first, response.Value.Body)
		})
		if err != nil {
			return p.Record{}, err
		}
		return res.With(core.Response.Of(core.OperationOK(response.Value.Head, stream))), nil
	},
})

type hostedLoop struct {
	*hostedRequest
	ctx             context.Context
	scope           *p.StepScope
	yield           p.Yield[*j.Object]
	merge           *mergeState
	workers         sync.WaitGroup
	mu              sync.Mutex
	calls           map[*p.Call]func()
	remaining       int64
	limited, forced bool
}

func (l *hostedLoop) openSubRequest(op core.ProtocolOp, req p.Record) (core.OperationResult, func(), error) {
	entry, err := hostedSubRequestResolver(op)
	if err != nil {
		return core.OperationResult{}, nil, err
	}
	services := l.services.SubRequestServices()
	l.mu.Lock()
	if l.ctx.Err() != nil {
		l.mu.Unlock()
		return core.OperationResult{}, nil, context.Cause(l.ctx)
	}
	call := l.scope.Run(entry, req, services)
	release := sync.OnceFunc(func() {
		l.mu.Lock()
		delete(l.calls, call)
		l.mu.Unlock()
		l.scope.Cancel(call)
	})
	l.calls[call] = release
	l.mu.Unlock()
	result, err := call.Wait()
	if err != nil {
		release()
		return core.OperationResult{}, nil, err
	}
	return core.Response.Get(result), release, nil
}
func (l *hostedLoop) releaseAll() {
	l.mu.Lock()
	var pending []func()
	for _, release := range l.calls {
		pending = append(pending, release)
	}
	l.mu.Unlock()
	for _, release := range pending {
		release()
	}
}
func (l *hostedLoop) runSubRequest(op core.ProtocolOp, req p.Record) (core.OperationResult, error) {
	result, release, err := l.openSubRequest(op, req)
	if err == nil {
		release()
	}
	return result, err
}
func (l *hostedLoop) run(req p.Record, call *p.Call, body any) error {
	l.remaining, l.limited = j.ReadSafeInteger(l.payload.Field("max_tool_calls"))
	l.forced = isForcedServerToolChoice(l.payload.Field("tool_choice"), l.dispatchers)
	for iteration := 1; ; iteration++ {
		round := &hostedRound{hostedLoop: l, iteration: iteration, payload: l.payload, open: make(map[int64]*openHostedItem)}
		if err := round.read(call, body); err != nil {
			return err
		}
		usage, err := SumUsage(l.merge.usage, round.usage)
		if err != nil {
			return err
		}
		l.merge.usage = usage
		if round.streamErr != nil {
			if common.IsAbortedOperationStreamError(round.streamErr) || l.ctx.Err() != nil || l.merge.model == "" {
				l.yield.Err(round.streamErr)
				return nil
			}
			detail := shared.ToInternalDebugError(common.OperationStreamErrorToError(round.streamErr))
			event := hostedErrorEvent("Upstream stream failed mid-response: " + StreamErrorMessage(round.streamErr))
			event.Set("provider_specific_fields", shared.InternalDebugErrorFields(detail))
			return l.fail(event)
		}
		if l.ctx.Err() != nil {
			l.yield.Err(abortedStreamErrorFromSignal(l.ctx))
			return nil
		}
		if round.status == "bare-error-pre-shell" {
			return l.terminal("failed", round.detail)
		}
		aborted, err := round.materializeServerToolItems()
		if err != nil || aborted {
			return err
		}
		if round.status == "error" {
			return nil
		}
		if round.status == "completed" && len(round.slots) == 0 && !round.clientCall && round.rejected && !round.answer {
			return l.fail(hostedErrorEvent("Upstream model only invoked disallowed hosted tools and produced no answer."))
		}
		if round.status != "completed" || round.clientCall || len(round.slots) == 0 {
			return l.terminal(round.status, round.detail)
		}
		l.payload, err = l.nextPayload()
		if err != nil {
			return err
		}
		if l.ctx.Err() != nil {
			l.yield.Err(abortedStreamErrorFromSignal(l.ctx))
			return nil
		}
		call = l.scope.Next(req.With(core.Payload.Of(l.payload)))
		res, err := call.Wait()
		if err != nil {
			l.scope.Cancel(call)
			return err
		}
		result := core.Response.Get(res)
		if l.ctx.Err() != nil {
			l.scope.Cancel(call)
			l.yield.Err(abortedStreamErrorFromSignal(l.ctx))
			return nil
		}
		if !result.OK() {
			l.scope.Cancel(call)
			failure := core.OperationErrorOf(result)
			if failure.Kind == core.FailureAborted {
				l.yield.Err(&protocol.StreamError{Kind: protocol.StreamAborted, Cause: failure.Cause})
				return nil
			}
			event, err := errorEventFromOperationError(failure)
			if err != nil {
				return err
			}
			return l.fail(event)
		}
		body = result.Value.Body
	}
}
func (l *hostedLoop) nextPayload() (*j.Object, error) {
	history := l.canonicalInput.ShallowCopy()
	history.Append(l.merge.materializeAccumulatedOutput().Items()...)
	input, err := expandServerToolHistory(history, l.active, l.codec)
	if err != nil {
		return nil, err
	}
	next := without(l.payload, "max_tool_calls")
	next.Set("input", input)
	if l.limited && l.remaining <= 0 {
		l.afterHostedBudget(next, input)
		return next, nil
	}
	if l.limited {
		next.Set("max_tool_calls", j.Int(l.remaining))
	}
	if l.forced {
		if choice := obj(next, "tool_choice"); hType(choice) == "allowed_tools" {
			next.Set("tool_choice", with(choice, "mode", "auto"))
		} else {
			next.Set("tool_choice", "auto")
		}
	}
	return next, nil
}
func abortedStreamErrorFromSignal(ctx context.Context) error { return protocol.AbortedStreamError(ctx) }
func hostedErrorEvent(message string) *j.Object {
	return j.NewObject(j.M("type", "error"), j.M("code", "server_error"), j.M("message", message), j.M("param", nil))
}
func hostedErrorObject(e *core.OperationError) *j.Object {
	if e.Kind == core.FailureProtocol {
		return hObj(e.Protocol)
	}
	if e.Body.Kind == protocol.BodyJSON {
		return hObj(e.Body.Value)
	}
	return nil
}
func hostedErrorText(e *core.OperationError) string {
	if e.Kind == core.FailureProtocol {
		return protocol.JSONText(e.Protocol)
	}
	switch e.Body.Kind {
	case protocol.BodyJSON:
		return protocol.JSONText(e.Body.Value)
	case protocol.BodyText:
		return e.Body.Text
	case protocol.BodyBytes:
		if len(e.Body.Bytes) > 0 {
			return core.FormatBodySnippet(e.Body, core.SnippetChars)
		}
	}
	return ""
}
func errorEventFromOperationError(e *core.OperationError) (*j.Object, error) {
	if e.Kind == core.FailureTransport {
		return nil, e.Cause
	}
	if body := hostedErrorObject(e); body != nil {
		return with(body, "type", "error"), nil
	}
	message := hostedErrorText(e)
	if message == "" {
		message = fmt.Sprintf("Upstream returned HTTP %d", e.Head.Status)
	}
	return hostedErrorEvent(message), nil
}
func responseErrorFromEvent(event *j.Object) any {
	payload := obj(event, "error")
	if payload == nil {
		payload = without(event, "type", "sequence_number")
	}
	if _, ok := payload.String("code"); !ok {
		return nil
	}
	return payload
}
func (l *hostedLoop) fail(event *j.Object) error {
	l.emit(event)
	return l.terminal("failed", responseErrorFromEvent(event))
}
func (l *hostedLoop) emit(event *j.Object) {
	l.yield.Ok(with(event, "sequence_number", j.Int(l.merge.sequence)))
	l.merge.sequence++
}

var synthesizedTerminalFrame = map[string]string{"completed": "response.completed", "failed": "response.failed", "incomplete": "response.incomplete"}

func (l *hostedLoop) terminal(kind string, detail any) error {
	response, err := l.synthesizeTerminalEnvelope(kind, detail)
	if err != nil {
		return err
	}
	l.emit(j.NewObject(j.M("type", synthesizedTerminalFrame[kind]), j.M("sequence_number", j.Int(l.merge.sequence)), j.M("response", response)))
	return nil
}
func (l *hostedLoop) synthesizeTerminalEnvelope(kind string, detail any) (*j.Object, error) {
	m := l.merge
	if m.model == "" {
		return nil, errors.New("Server-tool shim cannot synthesize an OpenAI Responses terminal envelope before upstream `response.created` reports a model.")
	}
	if m.snapshot == nil {
		return nil, errors.New("Server-tool shim cannot synthesize an OpenAI Responses terminal envelope before upstream `response.created` is captured.")
	}
	response := without(m.snapshot, "tool_choice", "max_tool_calls")
	response.Set("id", m.id)
	response.Set("object", "response")
	response.Set("model", m.model)
	response.Set("status", kind)
	response.Set("output", m.materializeAccumulatedOutput())
	tools, err := m.echoedTools(l.active)
	if err != nil {
		return nil, err
	}
	response.Set("tools", tools)
	response.Set("tool_choice", restoreEchoedToolChoice(m.choice, l.active))
	response.Set("max_tool_calls", m.maxCalls)
	if m.usage != nil {
		response.Set("usage", m.usage)
	}
	if kind == "failed" {
		response.Set("error", detail)
	} else if kind == "incomplete" {
		response.Set("incomplete_details", detail)
	}
	return response, nil
}
