package geminigeneratecontent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"

	cc "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	g "github.com/XiaoMengXinX/Floway-Go/internal/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

const iterationCap = 30

type slot struct {
	id            string
	helper        *helper
	call          object
	sig           string
	done, started chan struct{}
	execution
	err     error
	aborted bool
}

func (h *helper) dispatch(ctx context.Context, wg *sync.WaitGroup, r *toolRunner, part object, iteration int) *slot {
	call := field(part, "functionCall")
	id, ok := call.String("id")
	if !ok {
		var b [8]byte
		rand.Read(b[:])
		b[6] = b[6]&15 | 64
		id = h.prefix + hex.EncodeToString(b[:])
	}
	slot := &slot{id: id, helper: h, call: call, sig: str(part, signature)}
	args := field(call, "args")
	if iteration > iterationCap {
		slot.execution = failureResult(h.kind, args, h.limit)
		return slot
	}
	browse := h.kind == urlType
	values, msg := extract(args, browse)
	if msg != "" {
		slot.execution = failureResult(h.kind, args, msg)
		return slot
	}
	skipped := 0
	if browse {
		left := maxURLs - r.usedURLs
		if left == 0 {
			slot.execution = failureResult(h.kind, j.NewObject(j.M("urls", values)), "URL context limit (20 URLs per request) reached. Answer using the pages already retrieved.")
			return slot
		}
		if left < values.Len() {
			skipped = values.Len() - left
			values = j.NewArray(values.Items()[:left]...)
		}
		r.usedURLs += values.Len()
	}
	slot.start(ctx, wg, func(started chan<- struct{}) (execution, error) {
		b, err := r.search.ResolveBackend(ctx)
		if err != nil {
			return execution{}, err
		}
		// Queue only resolved calls, so a pending lookup cannot stall another call.
		r.dispatchMu.Lock()
		previous := r.previous
		r.previous = slot
		r.dispatchMu.Unlock()
		if previous != nil {
			select {
			case <-previous.started:
			case <-previous.done:
			case <-ctx.Done():
				return execution{}, context.Cause(ctx)
			}
		}
		if browse {
			return r.runURLs(ctx, b, values, iteration, skipped, started)
		}
		return r.runSearch(ctx, b, h.kind, values, iteration, started)
	})
	return slot
}
func (s *slot) start(ctx context.Context, wg *sync.WaitGroup, run func(chan<- struct{}) (execution, error)) {
	if ctx.Err() != nil {
		s.aborted = true
		return
	}
	s.done = make(chan struct{})
	s.started = make(chan struct{})
	launched := make(chan struct{})
	wg.Go(func() {
		defer close(s.done)
		close(launched)
		s.execution, s.err = run(s.started)
		s.aborted = ctx.Err() != nil
	})
	<-launched
}
func (s *slot) wait(ctx context.Context) error {
	if s.done != nil {
		select {
		case <-s.done:
		case <-ctx.Done():
			select {
			case <-s.done:
			default:
				return wire.AbortedStreamError(ctx)
			}
		}
	}
	if s.aborted {
		return wire.AbortedStreamError(ctx)
	}
	return s.err
}
func (s *slot) expose(req *prepared, calls, responses *j.Array) error {
	common := j.NewObject(j.M("toolType", s.helper.kind), j.M("id", s.id))
	calls.Append(j.NewObject(j.M("toolCall", with(common, "args", s.result.Field("toolCallArgs")))))
	replay := j.NewObject(j.M("v", j.Int(replayVersion)), j.M("toolType", s.helper.kind), j.M("functionCall", s.call))
	if s.sig != "" {
		replay.Set("upstreamThoughtSignature", s.sig)
	}
	replay.Set("data", s.result.Field("replayData"))
	sig, err := req.codec.Encode(replay)
	if err != nil {
		return err
	}
	responses.Append(j.NewObject(j.M("toolResponse", with(common, "response", s.result.Field("toolResponse"))), j.M(signature, sig)))
	return nil
}

type turn struct {
	meta, candidate, feedback, usage object
	raw                              *g.PartList
	clients, signatures              *j.Array
	calls                            []*slot
	failure                          error
	failed                           bool
}

func signatureOnly(part object) bool { return !g.HasPartData(part) && has(part, signature) }
func placeholder(part object) bool {
	return part.Field("text") == "" && part.Field("thought") != true && !hasPartContent(part) && !has(part, signature)
}
func frameMetadata(meta object) object {
	return j.NewObject(j.M("responseId", meta.Field("responseId")), j.M("modelVersion", meta.Field("modelVersion")))
}
func modelFrame(meta object, a *j.Array) object {
	return with(frameMetadata(meta), "candidates", j.NewArray(j.NewObject(j.M("index", j.Int(0)), j.M("content", content("model", a)))))
}
func terminalFrame(req *prepared, t *turn, meta, usage object) object {
	out := frameMetadata(meta)
	if t.feedback != nil {
		out.Set("promptFeedback", t.feedback)
	} else {
		t.candidate.Set("index", j.Int(0))
		for _, h := range req.tools {
			if h.enabled {
				h.apply(t.candidate)
			}
		}
		out.Set("candidates", j.NewArray(t.candidate))
	}
	if usage != nil {
		out.Set("usageMetadata", usage)
	}
	return out
}
func demote(payload object) object {
	cfg := field(payload, "toolConfig")
	fn := field(cfg, "functionCallingConfig")
	if str(fn, "mode") != "ANY" {
		return payload
	}
	mode := "AUTO"
	if arr(fn, "allowedFunctionNames").Len() > 0 {
		mode = "VALIDATED"
	}
	return with(payload, "toolConfig", with(cfg, "functionCallingConfig", with(fn, "mode", mode)))
}

type loop struct {
	*prepared
	*toolRunner
	ctx       context.Context
	wg        sync.WaitGroup
	yield     p.Yield[object]
	scope     *p.StepScope
	iteration int
}

func (l *loop) consume(stream cc.EventStream, call *p.Call) (*turn, error) {
	reader, err := stream.Open(l.scope)
	if err != nil {
		return nil, err
	}
	defer reader.Discard()
	if call != nil {
		defer l.scope.Cancel(call)
	}
	t := &turn{meta: j.NewObject(), candidate: j.NewObject(), raw: g.NewPartList(j.NewArray()), clients: j.NewArray(), signatures: j.NewArray()}
	for item, err := range reader.All() {
		if err != nil {
			return nil, err
		}
		if item.Err != nil {
			t.failure = item.Err
			break
		}
		e := item.Value
		if g.IsErrorEvent(e) {
			l.yield(item)
			t.failed = true
			continue
		}
		for _, k := range []string{"responseId", "modelVersion"} {
			if has(e, k) {
				t.meta.Set(k, e.Field(k))
			}
		}
		if has(e, "usageMetadata") {
			t.usage = field(e, "usageMetadata")
		}
		if feedback := field(e, "promptFeedback"); g.IsPromptBlockReason(feedback.Field("blockReason")) {
			t.feedback = feedback
			break
		}
		output := j.NewArray()
		for _, v := range arr(e, "candidates").All() {
			cand := as(v)
			if index := cand.Field("index"); index != nil && index != j.Undefined && index != j.Int(0) {
				continue
			}
			for _, v := range parts(cand).All() {
				part := as(v)
				if _, err := t.raw.Append(v); err != nil {
					return nil, err
				}
				switch {
				case field(part, "functionCall") != nil:
					if h := l.active[str(field(part, "functionCall"), "name")]; h != nil {
						t.calls = append(t.calls, h.dispatch(l.ctx, &l.wg, l.toolRunner, part, l.iteration))
					} else {
						t.clients.Append(part)
					}
				case signatureOnly(part):
					t.signatures.Append(part)
				case !placeholder(part):
					output.Append(part)
				}
			}
			if metadata := without(cand, "content"); metadata.Len() > 0 {
				t.candidate.Assign(metadata)
				t.candidate.Set("index", j.Int(0))
			}
		}
		if output.Len() > 0 {
			l.yield.Ok(modelFrame(t.meta, output))
		}
	}
	return t, nil
}
func (l *loop) results(t *turn, meta object) (*j.Array, error) {
	responses, calls, visible := j.NewArray(), j.NewArray(), j.NewArray()
	for _, slot := range t.calls {
		if err := slot.wait(l.ctx); err != nil {
			return nil, err
		}
		slot.helper.commit(slot.execution)
		responses.Append(responsePart(slot.call, slot.result))
		if l.include {
			if err := slot.expose(l.prepared, calls, visible); err != nil {
				return nil, err
			}
		}
	}
	if calls.Len() > 0 {
		l.yield.Ok(modelFrame(meta, calls))
		l.yield.Ok(modelFrame(meta, visible))
	}
	return responses, nil
}
func (l *loop) run(r p.Record, stream cc.EventStream) error {
	var call *p.Call
	defer func() {
		if call != nil {
			l.scope.Cancel(call)
		}
	}()
	meta := j.NewObject()
	var usage object
	payload := l.payload
	for l.iteration = 1; ; l.iteration++ {
		t, err := l.consume(stream, call)
		call = nil
		if err != nil {
			return err
		}
		meta.Assign(t.meta)
		usage, err = sumUsage(usage, t.usage)
		if err != nil {
			return err
		}
		switch {
		case t.failure != nil:
			if l.ctx.Err() != nil && !c.IsAbortedOperationStreamError(t.failure) {
				t.failure = wire.AbortedStreamError(l.ctx)
			}
			l.yield.Err(t.failure)
			return nil
		case l.ctx.Err() != nil:
			l.yield.Err(wire.AbortedStreamError(l.ctx))
			return nil
		case t.feedback != nil:
			l.yield.Ok(terminalFrame(l.prepared, t, meta, usage))
			return nil
		case t.failed:
			return nil
		case !g.IsTerminalFinishReason(t.candidate.Field("finishReason")):
			l.yield.Err(&wire.StreamError{Kind: wire.StreamIncomplete, Message: g.MissingTerminalMessage})
			return nil
		}
		results, err := l.results(t, meta)
		if err != nil {
			if c.IsAbortedOperationStreamError(err) {
				l.yield.Err(err)
				return nil
			}
			return err
		}
		if len(t.calls) == 0 || t.clients.Len() > 0 {
			t.clients.Append(t.signatures.Items()...)
			if t.clients.Len() > 0 {
				l.yield.Ok(modelFrame(meta, t.clients))
			}
			l.yield.Ok(terminalFrame(l.prepared, t, meta, usage))
			return nil
		}
		contents := arr(payload, "contents").ShallowCopy()
		contents.Append(content("model", t.raw.Array()), content("user", results))
		payload = with(demote(payload), "contents", contents)
		if l.ctx.Err() != nil {
			l.yield.Err(wire.AbortedStreamError(l.ctx))
			return nil
		}
		call = l.scope.Next(r.With(core.Payload.Of(payload)))
		res, err := call.Wait()
		if l.ctx.Err() != nil {
			l.yield.Err(wire.AbortedStreamError(l.ctx))
			return nil
		}
		if err != nil {
			return err
		}
		result := core.Response.Get(res)
		if !result.OK() {
			e := core.OperationErrorOf(result)
			switch e.Kind {
			case core.FailureAborted:
				l.yield.Err(&wire.StreamError{Kind: wire.StreamAborted, Cause: e.Cause})
			case core.FailureTransport:
				return e.Cause
			default:
				l.yield.Ok(errorEvent(e))
			}
			return nil
		}
		stream = eventStream(res)
	}
}

type searchProvider func(*c.GatewayServices) searchService

func localSearch(s *c.GatewayServices) searchService { return localService{s.LocalWebSearch} }
func hostedStage(provider searchProvider) *p.Step {
	return p.MustStep(p.StepDef{Name: prefix + "run-hosted-tools", Request: p.Edge{Needs: targetNeeds, Provides: p.Spec{core.Payload.Required()}}, Response: replaceResponse, ShortCircuit: c.GatewayCoreResponse,
		Execute: func(_ context.Context, r p.Record, s *p.StepScope) (p.Record, error) {
			payload, model := core.ObjectPayload.Get(r), core.RequestModel.Get(r)
			target, err := pickTarget(model, payload)
			if err != nil {
				return p.Record{}, err
			}
			if isImageTarget(target) {
				return s.Next(r).Wait()
			}
			services := p.ServicesOf[*c.GatewayServices](s)
			req, msg, err := prepareTools(payload, model, target, services)
			if err != nil {
				return p.Record{}, err
			}
			if msg != "" {
				return reply(unavailable(msg)), nil
			}
			if req == nil {
				return s.Next(r).Wait()
			}
			res, err := s.Next(r.With(core.Payload.Of(req.payload))).Wait()
			if err != nil || len(req.active) == 0 || !core.Response.Get(res).OK() {
				return res, err
			}
			first := eventStream(res)
			out, err := p.NewStream(s, p.StreamOptions{MoveResources: []p.Resource{first}}, func(ctx context.Context, producer *p.StepScope, y p.Yield[object]) error {
				ctx, cancel := context.WithCancel(ctx)
				runner := &toolRunner{search: provider(services), keyID: services.Auth.APIKey.ID, images: services.ImageProcessor, options: req.options}
				runner.fetch = sync.OnceValue(func() c.ExternalImageFetcher {
					return c.NewExternalImageFetcher(services.ExternalResourceFetcher, c.ExternalImageFetcherOptions{MaxBytes: new(imageMaxBytes), Timeout: new(imageTimeout), AllowRedirect: func(url *weburl.URL) bool { return websearch.IsURLAllowed(url.String(), req.options) }})
				})
				l := &loop{prepared: req, toolRunner: runner, ctx: ctx, yield: y, scope: producer}
				defer l.wg.Wait()
				defer cancel()
				return l.run(r, first)
			})
			if err != nil {
				return p.Record{}, err
			}
			return replaceStream(res, out), nil
		}})
}
