package host

import (
	"context"
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func asObject(v any) *jsonx.Object { o, _ := v.(*jsonx.Object); return o }
func asArray(v any) *jsonx.Array   { a, _ := v.(*jsonx.Array); return a }
func spec(v any) p.Spec {
	o := asObject(v)
	if o == nil {
		return nil
	}
	out := make(p.Spec, 0, o.Len())
	for k, marker := range o.All() {
		out = append(out, p.Slot{Key: k, Presence: p.Presence(integer(marker))})
	}
	return out
}
func edge(v any) p.Edge {
	o := asObject(v)
	out := p.Edge{Needs: spec(o.Field("needs")), Provides: spec(o.Field("provides"))}
	for _, k := range asArray(o.Field("consumes")).All() {
		out.Consumes = append(out.Consumes, p.NewKey[any](str(k)))
	}
	return out
}

func branchTargets(raw any) p.Targets {
	o := asObject(raw)
	if o == nil {
		return nil
	}
	targets := make(p.Targets, 0, o.Len())
	for key, value := range o.All() {
		target := p.BranchTarget{Key: key}
		if fn, ok := value.(*Function); ok {
			target.ResolveContext = func(ctx context.Context) (*p.Pipeline, error) {
				v, err := CallSync(ctx, fn, jsonx.Undefined)
				graph, _ := v.(*p.Pipeline)
				return graph, err
			}
		} else {
			target.Pipeline, _ = value.(*p.Pipeline)
		}
		targets = append(targets, target)
	}
	return targets
}

func buildGraph(ctx context.Context, args []any) (result any, err error) {
	// Core stage constructors use MustStep for static definitions. Plugins
	// supply these declarations dynamically, so expose validation as a throw.
	defer func() {
		if v := recover(); v != nil {
			if e, ok := v.(error); ok {
				err = e
			} else {
				panic(v)
			}
		}
	}()
	op := str(args[0])
	o := asObject(args[1])
	name := str(o.Field("name"))
	request, response := o.Field("request"), o.Field("response")
	short := spec(o.Field("shortCircuit"))
	var services any
	if s := o.Field("services"); s != jsonx.Undefined {
		if s == true {
			services = p.Service()
		} else if fields := asObject(s); fields != nil {
			for k, marker := range fields.All() {
				if marker == true {
					fields.Define(k, p.Service())
				}
			}
			services = fields
		} else {
			services = false
		}
	}
	run := stageFunc{o.Field("execute")}
	switch op {
	case "space":
		return p.DefineSpace(), nil
	case "compile":
		graph, _ := args[1].(*p.Pipeline)
		return p.CompileContext(ctx, graph)
	case "compose":
		def := p.PipelineDef{Name: name, Request: spec(request), Response: spec(response)}
		for _, v := range asArray(o.Field("spaces")).All() {
			space, _ := v.(*p.Space)
			def.Spaces = append(def.Spaces, space)
		}
		for _, v := range asArray(o.Field("stages")).All() {
			if http, ok := v.(*httpStage); ok {
				def.Stages = append(def.Stages, http.stages...)
				continue
			}
			stage, _ := v.(p.Stage)
			def.Stages = append(def.Stages, stage)
		}
		return p.Compose(def)
	case "step":
		return p.DefineStep(p.StepDef{Name: name, Services: services, Request: edge(request), Response: edge(response), ShortCircuit: short,
			Execute: func(ctx context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
				return run.execute(ctx, req, &s.StageScope, s.NextWithOptions, nil)
			}})
	case "terminal":
		return p.DefineTerminal(p.TerminalDef{Name: name, Services: services, Request: spec(request), Response: spec(response),
			Execute: func(ctx context.Context, req p.Record, s *p.StageScope) (p.Record, error) {
				return run.execute(ctx, req, s, nil, nil)
			}})
	case "branch":
		def := p.BranchDef{Name: name, Services: services, Request: spec(request), ShortCircuit: short,
			Execute: func(ctx context.Context, req p.Record, s *p.BranchScope) (p.Record, error) {
				return run.execute(ctx, req, &s.StageScope, nil, s)
			}}
		if asObject(o.Field("to")) != nil && o.Field("dynamic") != true {
			def.Edges = []p.BranchEdge{}
		}
		for k, v := range asObject(o.Field("to")).All() {
			e := asObject(v)
			b := p.BranchEdge{Name: k, Request: edge(e.Field("request")), Response: edge(e.Field("response"))}
			if o.Field("dynamic") == true {
				def.Dynamic = &b
			} else {
				def.Edges = append(def.Edges, b)
			}
		}
		return p.DefineBranch(def)
	case "bind":
		b := args[1].(*p.Branch)
		if factory, ok := args[2].(*Function); ok {
			return b.BindFactoryContext(func(ctx context.Context) (p.Targets, error) {
				v, err := CallSync(ctx, factory, jsonx.Undefined)
				return branchTargets(v), err
			})
		}
		return b.Bind(branchTargets(args[2]))
	case "decode":
		protocol := core.ProtocolOp(str(o.Field("op")))
		return protocolDecoder(protocol, o), nil
	case "responses":
		return responsesDecoder(o), nil
	case "build":
		e := edge(o)
		return core.NewBuildHTTPRequestStage(core.ProtocolOp(str(o.Field("op"))), core.BuildHTTPRequestOptions{Name: name, Needs: e.Needs, Consumes: e.Consumes, Build: func(input core.BuildInput) (core.HTTPRequest, error) {
			data := object("upstream", snapshot(input.Upstream), "model", input.Model, "payload", input.Payload, "headers", headerArray(input.Headers))
			if input.Action != "" {
				data.Set("action", string(input.Action))
			}
			data.Assign(recordObject(input.Extra))
			build, ok := o.Field("build").(*Function)
			if !ok {
				return core.HTTPRequest{}, jsonx.TypeErrorf("%s is not a function", o.Field("build"))
			}
			v, err := build.realm.run(context.Background(), "buildRequest", build, data)
			if err != nil {
				return core.HTTPRequest{}, err
			}
			req := asObject(v)
			body := requestBody(obj(req, "body"))
			return core.HTTPRequest{URL: str(req.Field("url")), Method: str(req.Field("method")), Headers: headers(req.Field("headers")),
				Body: body}, nil
		}}), nil
	case "filter":
		f := o.Field("match")
		return core.NewFilterInboundHeadersStage(name, func(key string) bool { return mustValue[bool](Call(context.Background(), f, jsonx.Undefined, key)) }), nil
	}
	return nil, fmt.Errorf("Unknown pipeline operation %q", op)
}

func requestBody(body *jsonx.Object) common.HTTPRequestBody {
	if body == nil {
		return common.HTTPRequestBody{Kind: common.BodyNone}
	}
	b := common.HTTPRequestBody{Kind: common.BodyKind(textField(body, "kind"))}
	switch b.Kind {
	case common.BodyJSON:
		b.Value = body.Field("value")
		if ref, ok := b.Value.(*Reference); ok {
			// Compile once per replay plan. Keep the VM out of the pipeline's
			// resource graph and the blob reads out of the VM.
			b.Value = object("toJSON", jsonx.ToJSONFunc(func(jsonx.Value, string) (jsonx.Value, error) {
				return ref.realm.run(context.Background(), "requestJSON", ref)
			}))
			retain(b.Value.(*jsonx.Object), deferredBody{ref})
		}
	case common.BodyMultipart:
		b.Parts = multipartParts(array(body, "parts"))
	}
	return b
}

func snapshot(s *shared.UpstreamSnapshot) *jsonx.Object {
	return object("id", s.ID, "kind", s.Kind, "version", s.Version, "config", s.Config, "proxyFallbackList", proxyList(s.ProxyFallbackList))
}
func headers(v any) p.Headers {
	var out p.Headers
	for _, pair := range asArray(v).All() {
		a := asArray(pair)
		k := str(a.At(0))
		v := a.At(1)
		if secret, ok := v.(p.Secret[string]); ok {
			out = append(out, p.Hidden(k, secret))
		} else {
			out = append(out, p.Plain(k, str(v)))
		}
	}
	return out
}
func headerArray(hs p.Headers) *jsonx.Array {
	a := jsonx.NewArray()
	for _, h := range hs {
		var v any = h.Reveal()
		if h.IsSecret() {
			v = p.NewSecret(h.Reveal())
		}
		a.Append(jsonx.NewArray(h.Name, v))
	}
	return a
}

func graphBindings() *jsonx.Object {
	ops, spaces := jsonx.NewObject(), jsonx.NewObject()
	for _, op := range core.ProtocolOps {
		ops.Set(string(op), object("slug", op.Slug()))
		spaces.Set(string(op), op.Space())
	}
	return object("ops", ops, "isProtocolError", callback(isProtocolError), "spaces", spaces, "space", core.UpstreamSpace,
		"send", sendHTTP, "beta", core.AttachAnthropicBetaHeaderStage, "create", callback(buildGraph))
}

const graphSource = protocolOpsSource + `
const graph=go.graph.create;
// Apply the shared replacement rules in traversal order. LazyText and raw
// tokens keep their bridge tags for the replayable body encoder.
function packRequestJSON(raw,key,ancestors){
 const value=replaceJsonValue(raw,key);
 if(typeof value==="bigint")throw new TypeError("Do not know how to serialize a BigInt");
 if(value===null||typeof value!=="object"||isRawJson(value)||isLazyText(value))return pack(value);
 if(ancestors.has(value))throw new TypeError("Converting circular structure to JSON");
 ancestors.add(value);
 const array=Array.isArray(value),out=array?["a"]:["o",0];
 if(array){
  for(let i=0,n=value.length;i<n;i++)out.push(packRequestJSON(value[i],String(i),ancestors))
 }else{
  for(const k of Object.keys(value))out.push(k,packRequestJSON(value[k],k,ancestors))
 }
 ancestors.delete(value);
 return out
}
const need=Symbol(),opt=Symbol(),svc=Symbol(),dynamicEdge=Symbol();
function required(){return need}
function optional(){return opt}
function service(){return svc}
function slots(o,pipeline=false){
 if(o==null)return;
 return Object.fromEntries(Object.entries(o).map(([k,v])=>[k,v===(pipeline?required:need)?1:v===(pipeline?optional:opt)?2:0]))
}
function edge(e){if(e)return {needs:slots(e.needs),provides:slots(e.provides),consumes:e.consumes}}
const requestBodies=new WeakMap(),requestRefs=new WeakSet();
function nativeRequestBody(kind,load){
 const key=kind==="multipart"?"parts":"value",body={kind};
 let same=()=>Object.getOwnPropertyDescriptor(body,key)?.get===read;
 function write(value){
  Object.defineProperty(body,key,{enumerable:true,configurable:true,writable:true,value})
 }
 function read(){
  const value=load();
  write(value);
  const initial=fieldSnapshot(value);
  same=()=>fieldMatches(initial,body[key]);
  return value
 }
 Object.defineProperty(body,key,{get:read,set:write,enumerable:true,configurable:true});
 requestBodies.set(body,()=>body.kind===kind&&same());
 return body
}
// Comparing a forwarded field must not register JS references with the
// bridge. Only values actually sent to Go have a corresponding release.
function fieldSnapshot(v,seen=new Set()){
 if(v===null||typeof v!=="object"||values.has(v)||secrets.has(v)||JSON.isRawJSON(v)||seen.has(v))return v;
 if(v instanceof Uint8Array)return new Uint8Array(v);
 const array=Array.isArray(v),proto=Object.getPrototypeOf(v);
 if(!array&&proto!==Object.prototype&&proto!==null)return v;
 seen.add(v);
 const copy=[proto];
 for(const key of Object.keys(v))copy.push(key,fieldSnapshot(v[key],seen));
 seen.delete(v);
 return copy
}
function fieldMatches(copy,v){
 if(Object.is(copy,v))return true;
 if(copy instanceof Uint8Array)return v instanceof Uint8Array&&copy.length===v.length&&copy.every((b,i)=>b===v[i]);
 if(!Array.isArray(copy)||!v||typeof v!=="object"||Object.getPrototypeOf(v)!==copy[0])return false;
 const keys=Object.keys(v);
 return copy.length===2*keys.length+1&&keys.every((k,i)=>k===copy[2*i+1]&&fieldMatches(copy[2*i+2],v[k]))
}
// Preserve field identity for open-set handoffs. Native fields also need a
// snapshot because in-place JS edits must reach the next Go stage.
async function runStage(execute,req,s){
 if(s.local)pipelineResponse(req);
 if(!s.next&&!s.to){
  const result=await execute(req,makeScope(s));
  if(s.local)return pipelineRequest(s,result);
  return s.gateway?gatewayFields(result,s.op):result
 }
 const objects=new WeakMap(),primitives=new Map();
 function unchanged(key,v){
  if(s.local)return ()=>true;
  if(key==="outbound.http.body"){
   if(requestRefs.has(v))return ()=>v.kind==="json";
   const same=requestBodies.get(v);if(same)return same
  }
  const initial=fieldSnapshot(v);
  return ()=>fieldMatches(initial,v)
 }
 function identities(v){return typeof v==="object"&&v!==null||typeof v==="function"?objects:primitives}
 function remember(record,handles){
  for(const [key,raw] of Object.entries(record??{})){
   const v=pipelineUnwrap(raw);
   if(s.local ? !pipelineByRef(v) : (v===null||typeof v!=="object")&&key!=="outbound.dialStartedAt")continue;
   const index=identities(v);
   let fields=index.get(v);
   if(!fields)index.set(v,fields=new Map());
   fields.set(key,{unchanged:unchanged(key,v),handle:handles?.[key]})
  }
 }
 function original(k,v){
  const field=identities(v).get(v)?.get(k);
  if(field&&field.unchanged())return field
 }
 remember(req);
 const wrap=fn=>(r,options)=>{
  const saved=[],forward={};
  for(const k of Object.keys(r??{})){
   const f=original(k,r[k]);
   if(f&&!f.handle){
    saved.push(k);
    const items=s.gateway&&resources.get(r[k]);
    Object.defineProperty(forward,k,{value:items?[...items]:null,enumerable:true})
   }
   else Object.defineProperty(forward,k,{value:f?.handle??(s.gateway?gatewayValue(k,r[k],s.op):pipelineField(s,r[k])),enumerable:true})
  }
  const call=fn(r==null?r:forward,saved,options,s.gateway&&r!=null?new StageRef(r):undefined);
  const wait=call.wait;
  call.wait=async()=>{
   const [record,handles]=await wait();
   remember(record,handles);
   return record
  };
  return call
 };
 if(s.next)s.next=wrap(s.next);
 if(s.to)for(const k of Object.keys(s.to))s.to[k]=wrap(s.to[k]);
 const result=await execute(req,makeScope(s));
 if(!result)return result;
 const out={...result};
 for(const k of Object.keys(out)){
  const v=out[k],handle=original(k,v)?.handle;
  out[k]=handle?(s.gateway?withResources(handle,v):handle):(s.gateway?gatewayValue(k,v,s.op):pipelineField(s,v))
 }
 return out
}
function serviceMarker(v){return v===undefined?undefined:v===svc}
function stage(d){
 const v=d.services;
 const services=v&&typeof v==="object"&&!Array.isArray(v)
  ?Object.fromEntries(Object.entries(v).map(([k,m])=>[k,serviceMarker(m)])):serviceMarker(v);
 const run=d.execute;
 async function execute(req,s){
  try{
   // An abort between launch and this turn follows the synchronous part of execute.
   const queued=s.check(true),controller=queued&&new AbortController();
   if(controller)s.queuedSignal=controller.signal;
   const pending=runStage(run,req,s);
   if(controller)controller.abort(queued[0]);
   return await pending
  }catch(e){throw pipelineException(s,e)}
 }
 return {name:d.name,execute,shortCircuit:slots(d.shortCircuit),services}
}
function defineStep(d){return graph("step",{...stage(d),request:edge(d.request),response:edge(d.response)})}
function defineTerminal(d){return graph("terminal",{...stage(d),request:slots(d.request),response:slots(d.response)})}
function defineBranch(d){
 const dyn=d.to?.[dynamicEdge],edges=dyn?{all:dyn}:d.to;
 const to=Object.fromEntries(Object.entries(edges??{}).map(([k,v])=>[k,{request:edge(v.request),response:edge(v.response)}]));
 const b=graph("branch",{...stage(d),request:slots(d.request),to,dynamic:!!dyn});
 b.to=targets=>graph("bind",b,targets);
 return b
}
function compose(d){return graph("compose",{name:d.name,request:slots(d.request,true),response:slots(d.response,true),spaces:d.spaces,stages:d.stages})}
function compile(p){return graph("compile",p)}
function ok(value){return {ok:true,value}}
function err(error){return {ok:false,error}}
const secrets=new WeakMap();
function secret(v){const o={};Object.defineProperties(o,{toString:{value:()=>"[REDACTED]"},toJSON:{value:()=>"[REDACTED]"}});secrets.set(o,v);return Object.freeze(o)}
const isSecret=v=>secrets.has(v);
const unwrapSecret=v=>isSecret(v)?secrets.get(v):v;
function plain([k,v]){if(isSecret(v))throw new TypeError('Header "'+k+'" holds a Secret value and cannot be read as plain text');return v}
const same=(a,b)=>a.toLowerCase()===b.toLowerCase();
function setHeader(h,k,v){let added=false;const out=[];for(const p of h){if(!same(p[0],k))out.push(p);else if(!added){out.push([k,v]);added=true}}if(!added)out.push([k,v]);return out}
const P=modules["@floway-dev/pipeline"];
Object.assign(P,{required,optional,service,dynamic:e=>({[dynamicEdge]:e}),defineSpace:()=>graph("space",null),defineStep,defineTerminal,defineBranch,compose,compile,ok,err,secret,isSecret,unwrapSecret,
 getHeader:(h,k)=>{const p=h.find(([n])=>same(n,k));if(p)return plain(p)},
 getHeaders:(h,k)=>h.filter(([n])=>same(n,k)).map(plain),hasHeader:(h,k)=>h.some(([n])=>same(n,k)),
 setHeader,deleteHeader:(h,k)=>h.filter(([n])=>!same(n,k)),filterHeaders:(h,f)=>h.filter(([k,v])=>f(k,v)),
 headersFromWebHeaders:h=>[...[...h].filter(([k])=>k!=="set-cookie"),...h.getSetCookie().map(v=>["set-cookie",v])],headersToPlainEntries:h=>h.map(p=>[p[0],plain(p)])});
const U=modules["@floway-dev/upstream"],US=modules["@floway-dev/upstream-shared"];
function decodeProtocolStage(op,{name,stream,rawStream}={}){
 function responseBody(body){
  gatewayValue("response",ok({body}),op);
  return body
 }
 return graph("decode",{op,name,
  rawStream:rawStream&&(async(context,s,body)=>{
   const result=await rawStream({...context,scope:makeScope(s),body});
   if(result.ok)responseBody(result.value);
   return result
  }),
  stream:stream&&((context,s,frames)=>{
   const decode=stream(context);
   const body=createStream(makeScope(s),async function*(producer){
    const reader=producer.open(frames);
    try{yield* decode(reader,producer.signal)}finally{reader.discard()}
   },{moveResources:[frames]});
   return responseBody(body)
  })
 })
}
const UPSTREAM_REQUEST={upstream:required,model:required,payload:required};
Object.assign(U,{UPSTREAM_REQUEST,UPSTREAM_ANTHROPIC_REQUEST:{...UPSTREAM_REQUEST,anthropicBeta:required},
 UPSTREAM_OPENAI_RESPONSES_REQUEST:{...UPSTREAM_REQUEST,action:required},OPERATION_RESPONSE:{response:required,"outbound.dialStartedAt":optional},
 PROTOCOL_OPS:protocolOps(go.graph.ops),upstreamSpace:go.graph.space,protocolOpSpaces:go.graph.spaces,
 sendHttpStage:go.graph.send,attachAnthropicBetaHeaderStage:go.graph.beta,
 createBuildHttpRequestStage:function createBuildHttpRequestStage(op,d){return graph("build",{op,...d,needs:slots(d.needs)})},
 createDecodeProtocolResponseStage:(op,d)=>decodeProtocolStage(op,d),
 createDecodeOpenAIResponsesStage:options=>{
  const {name,compact}=options??{};
  return graph("responses",{name,
   compact:compact&&((body,source,payload,head)=>compact(body,{req:{model:source.model,payload},head}))
  })
 },
 createFilterInboundHeadersStage:d=>graph("filter",{name:d.name,match:k=>d.allow.some(x=>typeof x==="string"?same(k,x):x.test(k))}),
 operationResponseHead:r=>(r.ok?r.value:r.error).head??null,
 operationOk:(head,body)=>carryResources(ok({head,body}),streams.has(body)?body:undefined),
 protocolError:(status,error,headers=[])=>err({kind:"protocol",head:{status,headers},error}),
 rawError:(head,body)=>err({kind:"raw",head,body}),transportError:(error,head)=>err({kind:"transport",error,...head?{head}:{}}),
 abortedError:(signal,fallbackReason)=>err({kind:"aborted",reason:signal?.reason??fallbackReason}),
 isUnauthorizedOperationResponse:r=>!r.ok&&["raw","protocol"].includes(r.error.kind)&&r.error.head.status===401
});
`
