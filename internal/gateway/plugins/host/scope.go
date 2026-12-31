package host

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type dialTime time.Time

func recordObject(req p.Record) *jsonx.Object {
	result := jsonx.NewObject()
	for k, v := range req.All() {
		switch value := v.(type) {
		case *shared.UpstreamSnapshot:
			v = snapshot(value)
		case core.ResponsesAction:
			v = string(value)
		case p.Headers:
			v = headerArray(value)
		case time.Time:
			v = dialTime(value)
		case core.OperationResult:
			v = operationObject(value)
		}
		result.Define(k, v)
	}
	return result
}
func headObject(h core.ResponseHead) *jsonx.Object {
	return object("status", h.Status, "headers", headerArray(h.Headers))
}
func operationObject(res core.OperationResult) *jsonx.Object {
	if res.OK() {
		return object("ok", true, "value", object("head", headObject(res.Value.Head), "body", res.Value.Body))
	}
	e := core.OperationErrorOf(res)
	failure := object("kind", string(e.Kind))
	if e.Head != nil {
		failure.Set("head", headObject(*e.Head))
	}
	switch e.Kind {
	case core.FailureTransport:
		failure.Set("error", e.Cause)
	case core.FailureAborted:
		failure.Set("reason", e.Cause)
	case core.FailureProtocol:
		failure.Set("error", e.Protocol)
	case core.FailureRaw:
		b := bodyValue(e.Body)
		failure.Set("body", b)
	}
	return object("ok", false, "error", failure)
}
func operationResult(o *jsonx.Object, op core.ProtocolOp) core.OperationResult {
	ok := o.Field("ok") == true
	v, _ := o.Object("value")
	if !ok {
		v, _ = o.Object("error")
	}
	h, _ := v.Object("head")
	head := readHead(h)
	if ok {
		return core.OperationOK(head, typedResponse(op, v.Field("body")))
	}
	switch v.Field("kind") {
	case "protocol":
		return core.ProtocolErrorResult(head.Status, v.Field("error"), head.Headers)
	case "raw":
		b, _ := v.Object("body")
		return core.RawErrorResult(head, bufferedBody(b))
	case "aborted":
		return core.AbortedErrorResult(context.Background(), asError(v.Field("reason")))
	default:
		var ptr *core.ResponseHead
		if h != nil {
			ptr = &head
		}
		return core.TransportErrorResult(asError(v.Field("error")), ptr)
	}
}

// JS-only values cross the bridge by reference. The native custody checker sees
// the reachable streams separately from the explicit carry declaration.
func pipelineValue(box *jsonx.Array) *jsonx.Object {
	value := object("inside", box.At(1))
	retain(value, box.At(0).(*Reference))
	if declared := asArray(box.At(2)); declared != nil {
		if err := p.CarryResources(value, declared.Items()); err != nil {
			panic(err)
		}
	}
	return value
}

type recordMode uint8

const (
	plainRecord recordMode = iota
	jsRecord
	gatewayRecord
)

func stageRecordMode(s *p.StageScope) recordMode {
	if s == nil || s.HostContext().Value(jsHostKey{}) == true {
		return jsRecord
	}
	switch s.Services().(type) {
	case interface{ Upstreams() *core.UpstreamServices }:
		return gatewayRecord
	case *jsonx.Object:
		return jsRecord
	default:
		return plainRecord
	}
}

func stageValue(record p.Record) any {
	if v, ok := record.NullishValue(); ok {
		return v
	}
	return recordObject(record)
}

func stagePluginValue(record p.Record, mode recordMode) (any, error) {
	value := stageValue(record)
	if mode != gatewayRecord {
		return value, nil
	}
	if obj, ok := value.(*jsonx.Object); ok {
		if err := pipelineStageFields(obj); err != nil {
			return nil, err
		}
	}
	return value, nil
}

type stageField struct {
	key    string
	source *p.Record
}

func (mode recordMode) record(v any, op core.ProtocolOp, origin time.Time) p.Record {
	if v == nil || v == jsonx.Undefined {
		return p.NullishRecord(v)
	}
	var source *p.Record
	var kept, order p.Spec
	fields := []p.Field{}
	for k, x := range asObject(v).All() {
		order = append(order, p.Slot{Key: k})
		if c, ok := x.(carriedField); ok {
			if handle, ok := c.value.(goHandle); ok {
				f := handle.value.(stageField)
				value, _ := f.source.Get(k)
				carryField(value, c.resources)
				x = handle
			}
		}
		if h, ok := x.(goHandle); ok {
			if f, ok := h.value.(stageField); ok && f.key == k {
				if source == nil {
					source = f.source
				}
				if source == f.source {
					kept = append(kept, p.Slot{Key: k})
				} else {
					value, _ := f.source.Get(k)
					fields = append(fields, p.F(k, value))
				}
				continue
			}
		}
		switch mode {
		case jsRecord:
			if box := asArray(x); box != nil {
				x = pipelineValue(box)
			}
		case gatewayRecord:
			x = gatewayField(k, x, op, origin)
		}
		fields = append(fields, p.F(k, x))
	}
	if source != nil {
		return source.Project(kept).With(fields...).Project(order)
	}
	return p.NewRecord(fields...)
}

func gatewayField(k string, x any, op core.ProtocolOp, origin time.Time) any {
	if c, ok := x.(carriedField); ok {
		return carryField(gatewayField(k, c.value, op, origin), c.resources)
	}
	switch k {
	case "upstream":
		x = readSnapshot(asObject(x))
	case "inbound.http.raw":
		if x == nil {
			return (*p.Stream[[]byte])(nil)
		}
		x = stageStream[[]byte](x)
	case "inbound.http.body":
		x = inboundBody(asObject(x))
	case "inbound.http.response":
		x = inboundResponse(asObject(x))
	case "upstreamTranslation":
		x = stageTranslationMeta(asObject(x))
	case "candidate":
		x = stageCandidate(asObject(x))
	case "candidates":
		x = stageCandidates(asArray(x))
	case "outbound.http.body":
		x = requestBody(asObject(x))
	case "outbound.http.response":
		x = httpResponseResult(asObject(x))
	case "payload":
		x = typedPayload(op, x)
	case "inbound.http.headers", "outbound.http.headers":
		x = headers(x)
	case "anthropicBeta":
		x = stringsOf(asArray(x))
	case "action":
		x = core.ResponsesAction(str(x))
	case "response", "inbound.response":
		if o := asObject(x); o.Has("ok") {
			x = operationResult(o, op)
		}
	case "outbound.dialStartedAt":
		if ms, ok := jsonx.ReadFinite(x); ok {
			x = origin.Add(time.Duration(math.Round(ms * float64(time.Millisecond))))
		}
	}
	return x
}

type stageFunc struct{ fn any }

func (f stageFunc) execute(ctx context.Context, req p.Record, scope *p.StageScope, next func(p.Record, p.CallOptions) *p.Call, branch *p.BranchScope) (p.Record, error) {
	s := stageScope(scope)
	mode := stageRecordMode(scope)
	var op core.ProtocolOp
	if mode == gatewayRecord {
		op = protocolOp(scope, req)
		s.Set("op", string(op))
	}
	if next != nil {
		s.Set("next", startCall(next, req, mode, scope.Services(), op))
	}
	if branch != nil {
		targets := jsonx.NewObject()
		for _, k := range branch.TargetKeys() {
			targets.Set(k, startCall(func(in p.Record, options p.CallOptions) *p.Call { return branch.ToWithOptions(k, in, options) }, req, mode, scope.Services(), op))
		}
		s.Set("to", targets)
	}
	input, err := stagePluginValue(req, mode)
	if err != nil {
		return p.Record{}, err
	}
	result, err := Call(context.WithoutCancel(ctx), f.fn, jsonx.Undefined, input, s)
	if err != nil {
		return p.Record{}, err
	}
	return mode.record(result, op, f.fn.(*Function).realm.origin), nil
}

func callObject(c *p.Call, preserve bool, mode recordMode) *jsonx.Object {
	return object("call", c, "wait", asyncCallback(func(_ context.Context, _ []any) (any, error) {
		out, err := c.Wait()
		if err != nil {
			return nil, err
		}
		value, err := stagePluginValue(out, mode)
		if err != nil {
			return nil, err
		}
		if !preserve {
			return value, nil
		}
		if value == nil || value == jsonx.Undefined {
			return jsonx.NewArray(value), nil
		}
		handles := jsonx.NewObject()
		for k := range out.All() {
			handles.Define(k, goHandle{stageField{k, &out}})
		}
		return jsonx.NewArray(value, handles), nil
	}))
}

// A separate Done channel keeps context.AfterFunc on this adapter so that
// releasing an unused continuation also removes the JS event listener.
type callSignal struct {
	context.Context
	done   chan struct{}
	unlink *Function
}

func (s *callSignal) Done() <-chan struct{} { return s.done }
func (s *callSignal) AfterFunc(f func()) func() bool {
	stop := context.AfterFunc(s.Context, f)
	return func() bool {
		stopped := stop()
		if stopped {
			// Explicit cancel may be running inside the realm's current turn.
			go Call(context.Background(), s.unlink, jsonx.Undefined)
		}
		return stopped
	}
}

func launchCall(ctx context.Context, raw any, preserve bool, mode recordMode, launch func(p.CallOptions) *p.Call) (any, error) {
	o := asObject(raw)
	options := p.CallOptions{ParentAbortPending: o.Field("parentAbortPending") == true}
	var notify RegistrationCallback
	if o.Field("signal") == true {
		signal, abort := context.WithCancelCause(context.Background())
		options.Signal = signal
		if unlink, ok := o.Field("unlink").(*Function); ok {
			source := &callSignal{Context: signal, done: make(chan struct{}), unlink: unlink}
			options.Signal = source
			notify = func(reason any) { abort(asError(reason)); close(source.done) }
		} else {
			notify = func(reason any) { abort(asError(reason)) }
		}
	}
	// Use references for option values only. Retaining the whole request
	// changes runStage's field snapshots when a plugin retries a call.
	if prepare, ok := o.Field("prepare").(*Function); ok {
		keys := stringsOf(asArray(o.Field("keys")))
		if o.Field("keys") != jsonx.Undefined {
			options.Services = make(map[string]any, len(keys))
		}
		capture := RegistrationCallback(func(value any) {
			options.Services[keys[0]] = value
			keys = keys[1:]
		})
		_, err := CallSync(ctx, prepare, jsonx.Undefined, capture, notify)
		if err != nil {
			return nil, err
		}
	}
	c := launch(options)
	if err := c.StartErr(); err != nil {
		return nil, err
	}
	out := callObject(c, preserve, mode)
	if notify != nil {
		out.Set("abort", notify)
	}
	return out, nil
}

func startCall(start func(p.Record, p.CallOptions) *p.Call, orig p.Record, mode recordMode, services any, op core.ProtocolOp) callback {
	return func(ctx context.Context, a []any) (any, error) {
		input := a[0]
		for _, key := range stringsOf(asArray(a[1])) {
			fields := asObject(input)
			if items := array(fields, key); items != nil {
				value, _ := orig.Get(key)
				carryField(value, items.Items())
			}
			fields.Define(key, goHandle{stageField{key, &orig}})
		}
		in := mode.record(input, op, ctx.(*callbackContext).realm.origin)
		if ref, ok := a[3].(*Reference); ok {
			in = in.WithOrigin(ref)
		}
		return launchCall(ctx, a[2], true, mode, func(options p.CallOptions) *p.Call {
			if mode == gatewayRecord {
				if o := obj(asObject(a[2]), "overlay"); o != nil {
					options.ServiceSnapshot = overrideServices(services.(upstreamServices), o)
				}
			}
			return start(in, options)
		})
	}
}

func custodyFunctions(s p.Holder) *jsonx.Object {
	return object("cancel", callback(func(ctx context.Context, a []any) (any, error) {
		c, _ := a[0].(*p.Call)
		return jsonx.Undefined, p.CancelContext(ctx, s, c)
	}),
		"discard", callback(func(ctx context.Context, a []any) (any, error) {
			res, _ := a[0].(p.Resource)
			return jsonx.Undefined, p.DiscardContext(ctx, s, res)
		}),
		"open", callback(func(_ context.Context, a []any) (any, error) {
			_, inboundRaw := a[0].(*p.Stream[[]byte])
			stream, _ := p.AsStream[any](a[0])
			reader, err := stream.Open(s)
			if err != nil {
				return nil, err
			}
			// Register the pull before JS can discard the reader in the same turn.
			return object("start", callback(func(context.Context, []any) (any, error) {
				pending := reader.Start()
				return asyncCallback(func(context.Context, []any) (any, error) {
					item, ok, err := pending.Wait()
					if err != nil {
						if cause, ok := p.StreamPanicCause(err); ok {
							return object("panic", err, "cause", cause), nil
						}
						return nil, err
					}
					if !ok {
						return object("done", true, "value", jsonx.Undefined), nil
					}
					result := object("ok", item.OK())
					if item.OK() {
						result.Set("value", item.Value)
					} else if inboundRaw {
						result.Set("error", object("kind", "read_error", "error", item.Err))
					} else {
						result.Set("error", item.Err)
					}
					return object("value", result, "done", false), nil
				}), nil
			}), "discard", callback(func(ctx context.Context, _ []any) (any, error) { return jsonx.Undefined, reader.DiscardContext(ctx) })), nil
		}))
}
func scopeFunctions(s *p.Scope, stage *p.StageScope) *jsonx.Object {
	out := custodyFunctions(s)
	mode := stageRecordMode(stage)
	out.Set("local", mode == jsRecord)
	out.Set("gateway", mode == gatewayRecord)
	out.Set("assertions", s.AssertionsEnabled())
	out.Set("observe", callback(func(ctx context.Context, args []any) (any, error) {
		return observeAbort(s.Context())(ctx, args)
	}))
	out.Set("check", callback(func(_ context.Context, args []any) (any, error) {
		var cause error
		if args[0] == true {
			cause = stage.AbortSinceStart()
		} else {
			cause = context.Cause(s.Context())
		}
		if cause == nil {
			return nil, nil
		}
		if cause == p.ErrAborted {
			return jsonx.NewArray(jsonx.Undefined), nil
		}
		return jsonx.NewArray(cause), nil
	}))
	out.Set("run", callback(func(ctx context.Context, a []any) (any, error) {
		graph, _ := a[0].(*p.Compiled)
		svc := a[2]
		if stage != nil && mode != jsRecord && stage.Services() != nil {
			svc = stage.Services()
			if mode == gatewayRecord && asObject(a[2]) != nil {
				svc = overrideServices(svc.(upstreamServices), asObject(a[2]))
			}
		}
		if svc == jsonx.Undefined {
			svc = jsonx.NewObject()
		}
		input := a[1]
		return launchCall(ctx, a[3], false, mode, func(options p.CallOptions) *p.Call {
			var op core.ProtocolOp
			if mode == gatewayRecord && graph != nil {
				op = protocolOp(graph, p.Record{})
				if op == "" {
					op = core.ProtocolOp(textField(out, "op"))
				}
			}
			return s.RunWithOptions(graph, mode.record(input, op, ctx.(*callbackContext).realm.origin), svc, p.RunCallOptions{
				Signal: options.Signal, ParentAbortPending: options.ParentAbortPending,
			})
		})
	}))
	return out
}

func movedCustody(resources, calls any) p.DetachOptions {
	var opts p.DetachOptions
	for _, value := range asArray(resources).Items() {
		resource, _ := value.(p.Resource)
		opts.MoveResources = append(opts.MoveResources, resource)
	}
	for _, value := range asArray(calls).Items() {
		call, _ := value.(*p.Call)
		opts.MoveCalls = append(opts.MoveCalls, call)
	}
	return opts
}

func stageScope(s *p.StageScope) *jsonx.Object {
	out := scopeFunctions(&s.Scope, s)
	if out.Field("local") == true {
		out.Set("services", s.Services())
	} else if native, ok := s.Services().(upstreamServices); ok {
		out.Set("services", nativeServices{native})
	}
	out.Set("jsLog", s.HostContext().Value(jsHostKey{}) == true)
	out.Set("log", callback(func(ctx context.Context, a []any) (any, error) {
		log := s.LogContext(ctx)
		level, msg := str(a[0]), str(a[1])
		args := logValues(ctx, a[2], a[3])
		var fields []p.Field
		if o := asObject(args.At(0)); o != nil {
			fields = make([]p.Field, 0, o.Len())
			for k, v := range o.All() {
				fields = append(fields, p.F(k, v))
			}
		}
		switch level {
		case "warn":
			log.Warn(msg, fields...)
		case "error":
			log.Error(msg, asError(args.At(1)), fields...)
		case "debug":
			log.Debug(msg, fields...)
		default:
			log.Info(msg, fields...)
		}
		return jsonx.Undefined, nil
	}))
	out.Set("detach", callback(func(ctx context.Context, a []any) (any, error) {
		// Return custody in the registering JS turn so the worker can start
		// in a microtask before subsequent stream pulls.
		ready := make(chan *p.DetachedScope)
		err := s.DetachWithOptionsContext(ctx, movedCustody(a[1], a[2]), func(ctx context.Context, _ any, _ *p.Logger, worker *p.DetachedScope) error {
			ready <- worker
			_, err := Call(ctx, a[0], jsonx.Undefined)
			return err
		})
		if err != nil {
			return nil, err
		}
		return custodyFunctions(<-ready), nil
	}))
	streamFunctions(out, s, stageScope)
	return out
}
func streamFunctions[S p.ProducerScope[S]](out *jsonx.Object, s S, wrap func(S) *jsonx.Object) {
	local := out.Field("local") == true
	out.Set("create", callback(func(_ context.Context, a []any) (any, error) {
		move := movedCustody(a[2], a[3])
		opts := p.StreamOptions{MoveCalls: move.MoveCalls, MoveResources: move.MoveResources}
		if fn, ok := a[1].(*Function); ok {
			opts.StartDisposeUnopened = func(ctx context.Context, scope p.Holder) (func() error, error) {
				v, err := CallSync(ctx, fn, jsonx.Undefined, wrap(scope.(S)))
				wait, ok := v.(*Function)
				if !ok {
					return nil, err
				}
				return func() error {
					_, err := Call(context.Background(), wait, jsonx.Undefined)
					return err
				}, nil
			}
		}
		return p.NewStream[any](s, opts, func(ctx context.Context, producer S, yield p.Yield[any]) error {
			// The JS iterator observes cancellation through its AbortSignal.
			ctx = context.WithoutCancel(ctx)
			v, err := Call(ctx, a[0], jsonx.Undefined, wrap(producer))
			if err != nil {
				return err
			}
			iterator := asObject(v)
			for {
				item, err := method(ctx, iterator, "next")
				if err != nil {
					return err
				}
				val := asObject(item)
				if val.Field("done") == true {
					return nil
				}
				r := asObject(val.Field("value"))
				if r == nil {
					return p.ErrNotResult
				}
				if local {
					item := pipelineValue(asArray(r.Field("item")))
					if r.Field("ok") == true {
						yield.Ok(item)
					} else {
						yield.Err(asError(item))
					}
				} else if r.Field("media") == true {
					yield.Ok(mediaItem(obj(r, "value")))
				} else if r.Field("speech") == true {
					yield.Ok(speechItem(obj(r, "value")))
				} else if r.Field("wire") == true {
					yield.Err(readFailure(r.Field("error")))
				} else if r.Field("ok") == true {
					yield.Ok(r.Field("value"))
				} else {
					yield.Err(streamError(r.Field("error")))
				}
			}
		})
	}))
	out.Set("transform", callback(func(_ context.Context, a []any) (any, error) {
		stream, _ := p.AsStream[any](a[0])
		return p.TransformStream(s, stream, func(v any, out *p.Emitter[any]) error {
			events, err := CallSync(context.Background(), a[1], jsonx.Undefined, v)
			if err != nil {
				return err
			}
			for _, item := range asArray(events).All() {
				event := asArray(item)
				switch event.At(0) {
				case "item":
					out.Emit(pipelineValue(asArray(event.At(1))))
				case "failure":
					out.Fail(asError(pipelineValue(asArray(event.At(1)))))
				case "speech":
					out.Emit(speechItem(asObject(event.At(1))))
				case "wire":
					out.Fail(readFailure(event.At(1)))
				case "media":
					out.Emit(mediaItem(asObject(event.At(1))))
				case "emit":
					out.Emit(event.At(1))
				case "fail":
					out.Fail(streamError(event.At(1)))
				case "end":
					out.End()
				}
			}
			return nil
		})
	}))
}
func streamError(v any) error {
	o := asObject(v)
	if o == nil {
		return asError(v)
	}
	e := &common.StreamError{Kind: common.StreamErrorKind(str(o.Field("kind"))), Message: str(o.Field("message")), Raw: str(o.Field("raw"))}
	switch e.Kind {
	case "read_error":
		return asError(o.Field("error"))
	case common.StreamTransport:
		failure := asObject(o.Field("error"))
		kind := core.FailureTransport
		cause := failure.Field("error")
		if failure.Field("kind") == "aborted" {
			kind, cause = core.FailureAborted, failure.Field("reason")
		}
		inner := asError(cause)
		if kind == core.FailureTransport && cause == jsonx.Undefined {
			inner = errors.New("undefined")
		}
		e.Cause = &core.TransportFailure{Kind: kind, Cause: inner}
	case common.StreamAborted:
		e.Cause = asError(o.Field("reason"))
	case common.StreamParse:
		if cause, ok := o.Field("cause").(error); ok {
			e.Cause = cause
		} else if cause, ok := o.Field("error").(error); ok {
			e.Cause = cause
		}
	}
	return e
}

const scopeSource = stageServiceSource + `
class CarriedField{constructor(value,items){this.value=value;this.items=items}}
const speechStreams=new WeakSet(),wireStreams=new WeakSet(),mediaStreams=new WeakSet();
function gatewayValue(k,v,op){
 const item=v?.ok&&v.value;
 if(k==="inbound.http.response"&&streams.has(v?.body)){wireStreams.add(v.body);return v}
 if(k==="outbound.http.response"&&item?.body)wireStreams.add(item.body);
 if(k==="response"&&streams.has(item?.body)){
  responseBodies.add(item.body);
  if(op==="openaiAudioSpeech")speechStreams.add(item.body);
  if(op==="openaiImagesGenerations"||op==="openaiImagesEdits"||op==="openaiAudioTranscriptions")mediaStreams.add(item.body)
 }
 if(k==="outbound.http.body"&&v?.kind==="json"&&packData(v)===undefined)return {kind:"json",value:new StageRef(v)};
 return withResources(v,v)
}
function withResources(value,owner){
 const items=resources.get(owner);
 return items?new CarriedField(value,[...items]):value
}
function gatewayFields(result,op){
 return result==null?result:Object.fromEntries(Object.entries(result).map(([k,v])=>[k,gatewayValue(k,v,op)]))
}
const scopes=new WeakMap(),calls=new WeakMap();
class PipelineRef{constructor(value){this.value=value}}
function pipelineUnwrap(v){return v instanceof PipelineRef?v.value:v}
function pipelineException(s,e){return s.local?new PipelineRef(e):e}
function pipelineBox(s,v){
 const inside=[];
 if(s.assertions){
  const objects=new Set();
  function visit(x){
   if(streams.has(x))inside.push(x);
   else if(x!==null&&typeof x==="object"&&!ArrayBuffer.isView(x)&&!secrets.has(x))objects.add(x)
  }
  visit(v);
  for(const obj of objects){
   if(obj instanceof Map)Map.prototype.forEach.call(obj,(value,key)=>{visit(key);visit(value)});
   if(obj instanceof Set)Set.prototype.forEach.call(obj,visit);
   for(const key of Reflect.ownKeys(obj))visit(Object.getOwnPropertyDescriptor(obj,key)?.value)
  }
 }
 const carried=resources.get(v);
 return [new PipelineRef(v),inside,streams.has(v)?[v]:carried&&[...carried]]
}
function pipelineByRef(v){
 return v!=null&&typeof v!=="number"&&typeof v!=="boolean"&&typeof v!=="string"
}
function pipelineField(s,v){
 if(!s.local||!pipelineByRef(v))return v;
 return pipelineBox(s,v)
}
function pipelineRequest(s,r){
 return s.local&&r!=null?Object.fromEntries(Object.entries(r).map(([k,v])=>[k,pipelineField(s,v)])):r
}
function pipelineResponse(r){
 for(const key of Object.keys(r??{}))r[key]=pipelineUnwrap(r[key]);
 return r
}
function pipelineThrow(e){throw pipelineUnwrap(e)}
// Native cancellation propagates synchronously, but observeAbort enters JS on a later turn.
const signalChecks=new Set(),signalOwners=new WeakMap();
const releasedSignals=new FinalizationRegistry(ref=>signalChecks.delete(ref));
function refreshSignals(){for(const ref of signalChecks)ref.deref()?.check()}
function watchSignal(s){
 const controller=new AbortController(),ref=new WeakRef(controller);
 controller.check=()=>{const state=s.check(false);if(state)controller.abort(state[0])};
 controller.check();
 if(!controller.signal.aborted){
  signalChecks.add(ref);
  signalOwners.set(controller.signal,controller);
  releasedSignals.register(controller,ref);
  s.observe(signalObserver(ref))
 }
 return controller.signal
}
function signalObserver(ref){
 return reason=>{signalChecks.delete(ref);ref.deref()?.abort(reason)}
}
function serviceOverlay(base,merged,run=false){
 const out={ref:new StageRef(merged)};
 if(run){
  const child=childBindings.get(merged)??childBindings.get(merged.subRequestServices)??childBindings.get(merged.http?.fetcher);
  if(child){
   out.child=child.handle;
   base=child.source.deref()??{http:{}}
  }
 }
 if(merged.http?.fetcher!==base.http.fetcher)out.fetcher=u=>registryFetcher(merged.http.fetcher(u));
 if(merged.http?.capture!==base.http.capture){
  const capture=merged.http?.capture;
  out.capture=capture&&((input,open)=>{
   let reader;
   const body=open?readBody({read:()=> (reader??=open()).read(),cancel:r=>reader?.cancel(r)}):input.body;
   const recorder=capture({...input,body});
   return {recordResponse:h=>recorder.recordResponse(h),recordChunk:b=>recorder.recordChunk(b),finish:()=>recorder.finish(),cancel:r=>recorder.cancel(r),fail:e=>recorder.fail(e)}
  })
 }
 if(merged.repo!==base.repo)out.repo=merged.repo&&registryRepo(merged.repo);
 if("startedAt" in base){
  for(const key of ["startedAt","runtimeLocation","onClientDisconnectRetained","evictMismatchedOutboundWebSocket","withUpstreamKind"]){
   if(merged[key]!==base[key])out[key]=merged[key]
  }
  if(merged.externalResourceFetcher!==base.externalResourceFetcher){
   const f=merged.externalResourceFetcher;
   out.externalResourceFetcher=f&&registryFetcher(url=>f(new URL(url)))
  }
  if(merged.clientSignal&&merged.clientSignal!==base.clientSignal){
   const signal=merged.clientSignal;
   const {context,cancel}=go.deps.fetchContext();
   if(signal.aborted)cancel(signal.reason);
   else signal.addEventListener("abort",()=>cancel(signal.reason),{once:true});
   out.clientSignal=context
  }
  for(const key of ["dump","auth","localWebSearch","gatewayRepo","subRequestServices"]){
   if(key in merged&&merged[key]==null&&base[key]!=null)out[key]=null
  }
 }
 if(merged.attemptRetention!==base.attemptRetention){
  const r=merged.attemptRetention;
  out.attemptRetention=r&&{arm:()=>r.arm(),disarm:()=>r.disarm(),foregroundAborted:()=>r.foregroundAborted}
 }
 if(merged.fileStore!==base.fileStore)out.fileStore=merged.fileStore&&repoFilesAdapter(merged.fileStore);
 if(merged.gracefulInterrupt!==base.gracefulInterrupt){
  const i=merged.gracefulInterrupt;out.gracefulInterrupt=i&&{register:handler=>i.register(handler)}
 }
 if(merged.imageProcessor!==base.imageProcessor){
  const i=merged.imageProcessor;out.imageProcessor=i&&{compressToWebp:(...args)=>i.compressToWebp(...args)}
 }
 if(merged.responsesSession!==base.responsesSession){
  const s=merged.responsesSession;
  out.responsesSession=s&&{prefixHasher:s.prefixHasher,lookupLongestPrefix:(...args)=>s.lookupLongestPrefix(...args),upsert:r=>s.upsert(r),deleteAncestors:(...args)=>s.deleteAncestors(...args)}
 }
 if(merged.ws!==base.ws)out.ws=merged.ws&&stageSocketService(merged.ws);
 return out
}
function start(s,invoke,signal,services){
 const overlay=s.gateway&&services!==undefined?serviceOverlay(s.services,{...s.services,...services}):undefined;
 if(overlay)services=undefined;
 const keys=services===undefined?undefined:Object.keys(services??{});
 const prepare=keys||signal?.aborted?(capture,abort)=>{
  for(const k of keys??[])capture(services[k]);
  if(signal?.aborted)abort(signal.reason)
 }:undefined;
 let abort;
 const unlink=signal&&!signal.aborted?()=>{
  if(abort){signal.removeEventListener("abort",abort);abort=undefined}
 }:undefined;
 const c=invoke({signal:!!signal,keys,prepare,unlink,overlay,parentAbortPending:s.queuedSignal?.aborted===false});
 const p=c.wait().then(pipelineResponse,pipelineThrow);
 const entry={call:c.call};
 if(signal&&!signal.aborted){
  const notify=c.abort;
  abort=()=>{notify(signal.reason);refreshSignals()};
  signal.addEventListener("abort",abort,{once:true});
  entry.unlink=unlink
 }
 calls.set(p,entry);
 return p
}
function moveCalls(options){return options?.moveCalls?.map(call=>calls.get(call)?.call)}
function custody(s){
 return {
  cancel(p){
   const entry=calls.get(p);
   s.cancel(entry?.call);
   entry.unlink?.();
   refreshSignals()
  },
  discard:s.discard,
  open(stream){
   const reader=s.open(stream);
   return {
    async next(){
     const wait=reader.start(),item=await wait().catch(pipelineThrow);
     if(item.panic)throw new Error(item.panic.message,{cause:pipelineUnwrap(item.cause)});
     if(!item.done){
      const ref=item.value.ok?item.value.value:item.value.error;
      if(ref instanceof PipelineRef)item.value=ref.value
     }
     return item
    },
    return(){return {done:true}},
    discard:reader.discard,
    [Symbol.asyncIterator](){return this}
   }
  }
 };
}
function makeScope(s){
 function write(level,message,fields,error){
  // The fields container itself is outside each field's cycle path.
  if(fields!==undefined)fields={...fields};
  if(s.jsLog&&error!==undefined)error=new PipelineRef(error);
  s.log(level,message,...logArguments([fields,error],s.jsLog?"js":"native"))
 }
 const log=Object.fromEntries(["debug","info","warn"].map(k=>[k,(m,fields)=>write(k,m,fields)]));
 log.error=(m,error,fields)=>write("error",m,fields,error);
 const result={...custody(s),services:s.services,log,
  get signal(){
   const signal=s.signal??s.queuedSignal??watchSignal(s);
   Object.defineProperty(result,"signal",{value:signal,writable:true});
   return signal
  },
  set signal(value){
   if(s.close&&!value.aborted)value.addEventListener("abort",refreshSignals,{once:true});
   Object.defineProperty(result,"signal",{value,writable:true})
  },
  detach:s.detach&&((worker,options)=>{
   let task;
   const w=s.detach(()=>task,options?.moveResources,moveCalls(options));
   task=Promise.resolve().then(()=>worker(s.services,log,custody(w)))
  }),
  run:(p,r,services,options)=>{
   if(s.gateway)services=services===undefined||services===s.services?undefined:serviceOverlay(s.services,services,true);
   else s.run.retain=true;
   const request=s.gateway?gatewayFields(r,s.op):pipelineRequest(s,r);
   return start(s,o=>s.run(p,request,services,o),options?.signal)
  }
 };
 const edge=fn=>(r,options)=>start(s,o=>fn(r,o),options?.signal,options?.services);
 if(s.next)result.next=edge(s.next);
 if(s.to)result.to=Object.fromEntries(Object.entries(s.to).map(([k,f])=>[k,edge(f)]));
 scopes.set(result,s);return result
}
// A response handed to the gateway is always drained after its terminal
// error. Start that final turn before HTTP teardown can cancel the call.
const responseBodies=new WeakSet();
function createStream(scope,producer,options){
 const dispose=options?.onDisposeUnopened;
 const owner=scopes.get(scope);
 const stream=owner.create(s=>{
  let iterator;
  try{iterator=producer(makeScope(s))[Symbol.asyncIterator]()}
  catch(e){throw pipelineException(owner,e)}
  let ended=false,drain;
  return {next:async()=>{
   let r;
   try{r=await (drain??iterator.next())}catch(e){throw pipelineException(owner,e)}
   if(r.done)return r;
   if(ended)throw new Error("Stream yielded a value after terminal Err");
   const value=r.value;
   if(!value||typeof value!=="object"||!(value.ok===true&&"value" in value||value.ok===false&&"error" in value))
    throw new Error("Stream must yield Result values created with ok() or err()");
   if(!value.ok){
    ended=true;
    if(responseBodies.has(stream)){
     drain=Promise.resolve().then(()=>iterator.next());
     drain.catch(()=>{})
    }
   }
   if(mediaStreams.has(stream)&&value.ok)return {value:{...value,media:true}};
   if(speechStreams.has(stream)&&value.ok)return {value:{...value,speech:true}};
   if(wireStreams.has(stream)&&!value.ok)return {value:{...value,wire:true}};
   return owner.local?{value:{ok:value.ok,item:pipelineBox(owner,value)}}:r
  }}
 },dispose&&(s=>{
  // cancel can reenter JS here before the native call returns.
  refreshSignals();
  const task=dispose(makeScope(s));
  if(typeof task?.then==="function")return ()=>task
 }),options?.moveResources,moveCalls(options));
 return stream
}
function transformStream(scope,source,transform){
 const s=scopes.get(scope);
 const stream=s.transform(source,input=>{
  const events=[],item=input instanceof PipelineRef?input.value:null;
  const v=item?item.value:input;
  let ended=false;
  function send(op,x){
   if(ended)throw new Error("Cannot "+op+" after stream transform has ended");
   ended=op!=="emit";
   if(s.local&&op==="emit")events.push(["item",pipelineBox(s,item&&Object.is(v,x)?item:ok(x))]);
   else if(s.local&&op==="fail")events.push(["failure",pipelineBox(s,err(x))]);
   else if(op==="emit"&&speechStreams.has(stream))events.push(["speech",x]);
   else if(op==="emit"&&mediaStreams.has(stream))events.push(["media",x]);
   else if(op==="fail"&&wireStreams.has(stream))events.push(["wire",x]);
   else events.push([op,x])
  }
  try{transform(v,{emit:x=>send("emit",x),fail:e=>send("fail",e),end:()=>send("end")})}
  catch(e){throw pipelineException(s,e)}
  return events
 });
 return stream
}
const resources=new WeakMap();
function carryResources(v,items){
 if(typeof v!=="object"||v===null)throw new Error("carryResources target must be an object");
 const merged=new Set(resources.get(v));
 for(const item of Array.isArray(items)?items:[items]){
  if(item==null)continue;
  if(!streams.has(item))throw new Error("Invalid Resource passed to carryResources");
  merged.add(item)
 }
 if(merged.size)resources.set(v,merged);
 return v
}
Object.assign(P,{createStream,transformStream,carryResources,isStream:v=>streams.has(v),isResource:v=>streams.has(v)});
` + pipelineStagesSource
