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

func (f stageFunc) execute(ctx context.Context, req p.Record, scope *p.StageScope, next func(p.Record) *p.Call, branch *p.BranchScope) (p.Record, error) {
	s := stageScope(scope)
	if next != nil {
		s.Set("next", startCall(next, req))
	}
	if branch != nil {
		targets := jsonx.NewObject()
		for _, k := range branch.TargetKeys() {
			targets.Set(k, startCall(func(in p.Record) *p.Call { return branch.To(k, in) }, req))
		}
		s.Set("to", targets)
	}
	result, err := Call(context.WithoutCancel(ctx), f.fn, jsonx.Undefined, recordObject(req), s)
	if err != nil {
		return p.Record{}, err
	}
	return pipelineRecord(result, req), nil
}

func callObject(c *p.Call, preserve bool) (any, error) {
	if err := c.StartErr(); err != nil {
		return nil, err
	}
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
	})), nil
}
func startCall(start func(p.Record) *p.Call, orig p.Record) callback {
	return func(_ context.Context, a []any) (any, error) {
		in := pipelineRecord(a[0], p.Record{})
		var preserved []p.Field
		for _, key := range stringsOf(asArray(a[1])) {
			value, _ := orig.Get(key)
			preserved = append(preserved, p.F(key, value))
		}
		return callObject(start(in.With(preserved...)), true)
	}
}
func scopeFunctions(s *p.Scope, services any) *jsonx.Object {
	return object("observe", observeAbort(s.Context()), "run", callback(func(_ context.Context, a []any) (any, error) {
		graph, _ := a[0].(*p.Compiled)
		svc := services
		if svc == nil {
			svc = a[2]
		}
		return callObject(s.Run(graph, pipelineRecord(a[1], p.Record{}), svc), false)
	}), "cancel", callback(func(_ context.Context, a []any) (any, error) {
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
			return object("next", asyncCallback(func(context.Context, []any) (any, error) {
				item, ok, err := reader.Next()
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
			}), "discard", callback(func(context.Context, []any) (any, error) { return jsonx.Undefined, reader.Discard() })), nil
		}))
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
		return jsonx.Undefined, s.Detach(func(ctx context.Context, _ any, _ *p.Logger) error {
			_, err := Call(ctx, a[0], jsonx.Undefined)
			return err
		})
	}))
	streamFunctions(out, s, stageScope)
	return out
}
func streamFunctions[S p.ProducerScope[S]](out *jsonx.Object, s S, wrap func(S) *jsonx.Object) {
	out.Set("create", callback(func(_ context.Context, a []any) (any, error) {
		opts := p.StreamOptions{}
		for _, value := range asArray(a[2]).Items() {
			resource, _ := value.(p.Resource)
			opts.MoveResources = append(opts.MoveResources, resource)
		}
		for _, value := range asArray(a[3]).Items() {
			call, _ := value.(*p.Call)
			opts.MoveCalls = append(opts.MoveCalls, call)
		}
		if fn, ok := a[1].(*Function); ok {
			opts.OnDisposeUnopened = func() func() error {
				return func() error { _, err := Call(context.Background(), fn, jsonx.Undefined); return err }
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
function start(c){const p=c.wait();calls.set(p,c.call);return p}
function makeScope(s){
 const controller=new AbortController();
 s.observe?.(reason=>controller.abort(reason));
 const log=Object.fromEntries(["debug","info","warn","error"].map(k=>[k,(m,fields,error)=>s.log(k,m,fields,error)]));
 log.error=(m,error,fields)=>s.log("error",m,fields,error);
 const result={signal:controller.signal,services:s.services,log,detach:s.detach&&((worker)=>{
   let task;
   s.detach(()=>task);
   task=Promise.resolve().then(()=>worker(s.services,log))
  }),
  run:(p,r,services)=>{s.run.retain=true;return start(s.run(p,r,services))},cancel:p=>s.cancel(calls.get(p)),discard:s.discard,
  open(stream){
   const reader=s.open(stream);
   return {
    async next(){const item=await reader.next();if(!item.done)resultBrand.add(item.value);return item},
    return(){return {done:true}},
    discard:reader.discard,
    [Symbol.asyncIterator](){return this}
   }
  }
 };
 if(s.next)result.next=req=>start(s.next(req));
 if(s.to)result.to=Object.fromEntries(Object.entries(s.to).map(([k,f])=>[k,r=>start(f(r))]));
 scopes.set(result,s);return result
}
// A response handed to the gateway is always drained after its terminal
// error. Start that final turn before HTTP teardown can cancel the call.
const responseBodies=new WeakSet();
function createStream(scope,producer,options){
 const stream=scopes.get(scope).create(s=>{
  const iterator=producer(makeScope(s))[Symbol.asyncIterator]();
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
 },options?.onDisposeUnopened,options?.moveResources,options?.moveCalls?.map(call=>calls.get(call)));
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
