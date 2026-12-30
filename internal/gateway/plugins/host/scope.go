package host

import (
	"context"
	"errors"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"

	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

var origin = time.Now()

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
			v = float64(value.Sub(origin)) / float64(time.Millisecond)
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
func operationResult(o *jsonx.Object) core.OperationResult {
	ok := o.Field("ok") == true
	v, _ := o.Object("value")
	if !ok {
		v, _ = o.Object("error")
	}
	h, _ := v.Object("head")
	head := core.ResponseHead{Status: integer(h.Field("status")), Headers: headers(h.Field("headers"))}
	if ok {
		return core.OperationOK(head, v.Field("body"))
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
func pipelineRecord(v any, input p.Record) p.Record {
	fields := []p.Field{}
	for k, x := range asObject(v).All() {
		if h, ok := x.(goHandle); ok {
			if f, ok := h.value.(p.Field); ok && f.Name == k {
				fields = append(fields, f)
				continue
			}
		}
		switch k {
		case "upstream":
			if orig, ok := input.Get(k); ok {
				x = orig
			}
		case "inbound.http.headers", "outbound.http.headers":
			x = headers(x)
		case "anthropicBeta":
			x = stringsOf(asArray(x))
		case "action":
			x = core.ResponsesAction(str(x))
		case "response":
			if o := asObject(x); o.Has("ok") {
				x = operationResult(o)
			}
		case "outbound.dialStartedAt":
			if ms, ok := jsonx.ReadFinite(x); ok {
				x = origin.Add(time.Duration(ms * float64(time.Millisecond)))
			}
		}
		fields = append(fields, p.F(k, x))
	}
	return p.NewRecord(fields...)
}

type stageFunc struct{ fn any }

func (f stageFunc) execute(ctx context.Context, req p.Record, scope *p.StageScope, next func(p.Record, p.CallOptions) *p.Call, branch *p.BranchScope) (p.Record, error) {
	s := stageScope(scope)
	if next != nil {
		s.Set("next", startCall(next, req))
	}
	if branch != nil {
		targets := jsonx.NewObject()
		for _, k := range branch.TargetKeys() {
			targets.Set(k, startCall(func(in p.Record, options p.CallOptions) *p.Call { return branch.ToWithOptions(k, in, options) }, req))
		}
		s.Set("to", targets)
	}
	result, err := Call(context.WithoutCancel(ctx), f.fn, jsonx.Undefined, recordObject(req), s)
	if err != nil {
		return p.Record{}, err
	}
	return pipelineRecord(result, req), nil
}

func callObject(c *p.Call, preserve bool) *jsonx.Object {
	return object("call", c, "wait", asyncCallback(func(_ context.Context, _ []any) (any, error) {
		out, err := c.Wait()
		if err != nil {
			return nil, err
		}
		if !preserve {
			return recordObject(out), nil
		}
		handles := jsonx.NewObject()
		for k, v := range out.All() {
			handles.Define(k, goHandle{p.F(k, v)})
		}
		return jsonx.NewArray(recordObject(out), handles), nil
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

func launchCall(ctx context.Context, raw any, preserve bool, launch func(p.CallOptions) *p.Call) (any, error) {
	o := asObject(raw)
	var options p.CallOptions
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
	out := callObject(c, preserve)
	if notify != nil {
		out.Set("abort", notify)
	}
	return out, nil
}

func startCall(start func(p.Record, p.CallOptions) *p.Call, orig p.Record) callback {
	return func(ctx context.Context, a []any) (any, error) {
		in := pipelineRecord(a[0], p.Record{})
		var preserved []p.Field
		for _, key := range stringsOf(asArray(a[1])) {
			value, _ := orig.Get(key)
			preserved = append(preserved, p.F(key, value))
		}
		return launchCall(ctx, a[2], true, func(options p.CallOptions) *p.Call {
			return start(in.With(preserved...), options)
		})
	}
}

type custodyScope interface {
	p.Holder
	Cancel(*p.Call) error
	Discard(p.Resource) error
}

func custodyFunctions(s custodyScope) *jsonx.Object {
	return object("cancel", callback(func(_ context.Context, a []any) (any, error) {
		c, _ := a[0].(*p.Call)
		return jsonx.Undefined, s.Cancel(c)
	}),
		"discard", callback(func(_ context.Context, a []any) (any, error) {
			res, _ := a[0].(p.Resource)
			return jsonx.Undefined, s.Discard(res)
		}),
		"open", callback(func(_ context.Context, a []any) (any, error) {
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
						return nil, err
					}
					if !ok {
						return object("done", true, "value", jsonx.Undefined), nil
					}
					result := object("ok", item.OK())
					if item.OK() {
						result.Set("value", item.Value)
					} else {
						result.Set("error", item.Err)
					}
					return object("value", result, "done", false), nil
				}), nil
			}), "discard", callback(func(context.Context, []any) (any, error) { return jsonx.Undefined, reader.Discard() })), nil
		}))
}
func scopeFunctions(s *p.Scope, services any) *jsonx.Object {
	out := custodyFunctions(s)
	out.Set("observe", callback(func(ctx context.Context, args []any) (any, error) {
		return observeAbort(s.Context())(ctx, args)
	}))
	out.Set("check", callback(func(_ context.Context, args []any) (any, error) {
		cause := context.Cause(s.Context())
		// Host abort and cancel(call) can race the first JS turn. Deliver
		// those via observeAbort after the stage installs its listeners.
		if cause == nil || args[0] == true && (cause == p.ErrAborted || s.HostAborted()) {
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
		if _, ok := services.(*jsonx.Object); !ok && services != nil && services != jsonx.Undefined {
			svc = services
		}
		if svc == jsonx.Undefined {
			svc = jsonx.NewObject()
		}
		return launchCall(ctx, a[3], false, func(options p.CallOptions) *p.Call {
			return s.RunWithOptions(graph, pipelineRecord(a[1], p.Record{}), svc, p.RunCallOptions{Signal: options.Signal})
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
	out := scopeFunctions(&s.Scope, s.Services())
	if svc, ok := s.Services().(*jsonx.Object); ok {
		out.Set("services", svc)
	}
	out.Set("log", callback(func(_ context.Context, a []any) (any, error) {
		level, msg := str(a[0]), str(a[1])
		fields := []p.Field{}
		for k, v := range asObject(a[2]).All() {
			fields = append(fields, p.F(k, v))
		}
		switch level {
		case "warn":
			s.Log().Warn(msg, fields...)
		case "error":
			s.Log().Error(msg, asError(a[3]), fields...)
		case "debug":
			s.Log().Debug(msg, fields...)
		default:
			s.Log().Info(msg, fields...)
		}
		return jsonx.Undefined, nil
	}))
	out.Set("detach", callback(func(_ context.Context, a []any) (any, error) {
		// Return custody in the registering JS turn so the worker can start
		// in a microtask before subsequent stream pulls.
		ready := make(chan *p.DetachedScope)
		err := s.DetachWithOptions(movedCustody(a[1], a[2]), func(ctx context.Context, _ any, _ *p.Logger, worker *p.DetachedScope) error {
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
	out.Set("create", callback(func(_ context.Context, a []any) (any, error) {
		move := movedCustody(a[2], a[3])
		opts := p.StreamOptions{MoveCalls: move.MoveCalls, MoveResources: move.MoveResources}
		if fn, ok := a[1].(*Function); ok {
			opts.OnDisposeUnopenedScope = func(scope *p.Scope) error {
				_, err := Call(context.Background(), fn, jsonx.Undefined, custodyFunctions(scope))
				return err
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
				if r.Field("ok") == true {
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
			events, err := Call(context.Background(), a[1], jsonx.Undefined, v)
			if err != nil {
				return err
			}
			for _, item := range asArray(events).All() {
				event := asArray(item)
				switch event.At(0) {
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
		}
	}
	return e
}

const scopeSource = `
const scopes=new WeakMap(),calls=new WeakMap();
// Native cancellation propagates synchronously, but observeAbort enters JS on a later turn.
const signalChecks=new Set(),signalOwners=new WeakMap();
const releasedSignals=new FinalizationRegistry(ref=>signalChecks.delete(ref));
function refreshSignals(){for(const ref of signalChecks)ref.deref()?.check()}
function watchSignal(s,deferHostAbort){
 const controller=new AbortController(),ref=new WeakRef(controller);
 controller.check=(initial=false)=>{const state=s.check(initial);if(state)controller.abort(state[0])};
 controller.check(deferHostAbort);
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
function start(invoke,signal,services){
 const keys=services===undefined?undefined:Object.keys(services??{});
 const prepare=keys||signal?.aborted?(capture,abort)=>{
  for(const k of keys??[])capture(services[k]);
  if(signal?.aborted)abort(signal.reason)
 }:undefined;
 let abort;
 const unlink=signal&&!signal.aborted?()=>{
  if(abort){signal.removeEventListener("abort",abort);abort=undefined}
 }:undefined;
 const c=invoke({signal:!!signal,keys,prepare,unlink});
 const p=c.wait();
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
    async next(){const wait=reader.start(),item=await wait();if(!item.done)resultBrand.add(item.value);return item},
    return(){return {done:true}},
    discard:reader.discard,
    [Symbol.asyncIterator](){return this}
   }
  }
 };
}
function makeScope(s,deferHostAbort=true){
 const log=Object.fromEntries(["debug","info","warn","error"].map(k=>[k,(m,fields,error)=>s.log(k,m,fields,error)]));
 log.error=(m,error,fields)=>s.log("error",m,fields,error);
 const result={...custody(s),services:s.services,log,
  get signal(){
   const signal=watchSignal(s,deferHostAbort);
   Object.defineProperty(result,"signal",{value:signal,writable:true});
   return signal
  },
  set signal(value){Object.defineProperty(result,"signal",{value,writable:true})},
  detach:s.detach&&((worker,options)=>{
   let task;
   const w=s.detach(()=>task,options?.moveResources,moveCalls(options));
   task=Promise.resolve().then(()=>worker(s.services,log,custody(w)))
  }),
  run:(p,r,services,options)=>{
   s.run.retain=true;
   return start(o=>s.run(p,r,services,o),options?.signal)
  }
 };
 const edge=fn=>(r,options)=>start(o=>fn(r,o),options?.signal,options?.services);
 if(s.next)result.next=edge(s.next);
 if(s.to)result.to=Object.fromEntries(Object.entries(s.to).map(([k,f])=>[k,edge(f)]));
 scopes.set(result,s);return result
}
// A response handed to the gateway is always drained after its terminal
// error. Start that final turn before HTTP teardown can cancel the call.
const responseBodies=new WeakSet();
function createStream(scope,producer,options){
 const dispose=options?.onDisposeUnopened;
 const stream=scopes.get(scope).create(s=>{
  // A producer can first read its signal after yielding, well past stage startup.
  const iterator=producer(makeScope(s,false))[Symbol.asyncIterator]();
  let ended=false,drain;
  return {next:async()=>{
   const r=await (drain??iterator.next());
   if(r.done)return r;
   if(ended)throw new Error("Stream yielded a value after terminal Err");
   if(!resultBrand.has(r.value))throw new Error("Stream must yield Result values created with ok() or err()");
   if(!r.value.ok){
    ended=true;
    if(responseBodies.has(stream)){
     drain=Promise.resolve().then(()=>iterator.next());
     drain.catch(()=>{})
    }
   }
   return r
  }}
 },dispose&&(s=>dispose(custody(s))),options?.moveResources,moveCalls(options));
 return stream
}
function transformStream(scope,source,transform){
 return scopes.get(scope).transform(source,async v=>{
  const events=[];await transform(v,{emit:x=>events.push(["emit",x]),fail:e=>events.push(["fail",e]),end:()=>events.push(["end"])});return events
 })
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
`
