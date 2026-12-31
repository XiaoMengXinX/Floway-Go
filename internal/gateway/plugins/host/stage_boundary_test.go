package host

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func pluginGraph(t *testing.T, r *realm, src string, native ...any) *p.Compiled {
	t.Helper()
	ctx := t.Context()
	fn, err := r.run(ctx, "evaluate", `((h,native)=>{
 const P=h("@floway-dev/pipeline"),U=h("@floway-dev/upstream"),H=h("@floway-dev/http");
 const {defineStep,defineBranch,defineTerminal,compose,compile,service,required,optional,ok,err,createStream,carryResources}=P;
 const req={...U.UPSTREAM_REQUEST,"inbound.http.headers":required},res=U.OPERATION_RESPONSE;
 const spaces=[U.upstreamSpace,U.protocolOpSpaces.openaiEmbeddings];
 const pipeline=(stages,request=req,response=res)=>compose({name:"bridge",spaces,request,response,stages});
 const check=(v,msg)=>{if(!v)throw Error(msg)};
 const pass= (name,execute=(r,s)=>s.next(r))=>defineStep({name,execute});
 const decode=U.createDecodeProtocolResponseStage("openaiEmbeddings",{});
 const build=U.createBuildHttpRequestStage("openaiEmbeddings",{build:({payload})=>({url:"https://mock.test/",method:"POST",headers:[],body:{kind:"json",value:payload}})});
 `+src+`})`)
	if err != nil {
		t.Fatal(err)
	}
	v, err := Call(ctx, &Function{fn.(*Reference)}, nil, append([]any{ServerImport}, native...)...)
	if err != nil {
		t.Fatal(err)
	}
	return v.(*p.Compiled)
}
func gatewayRequest(payload any) p.Record {
	return p.NewRecord(core.Upstream.Of(&shared.UpstreamSnapshot{Kind: "custom", ID: "mock", Version: 3, Config: object("id", "before")}), core.RequestModel.Of(object("id", "model")), core.Payload.Of(payload), core.InboundHTTPHeaders.Of(p.Headers{}))
}
func stageModes(t *testing.T, run func(*testing.T, p.AssertionMode)) {
	for name, mode := range map[string]p.AssertionMode{"assert": p.AssertAlways, "production": p.AssertNever} {
		t.Run(name, func(t *testing.T) { run(t, mode) })
	}
}
func runNative(t *testing.T, g *p.Compiled, mode p.AssertionMode, req p.Record, svc any) p.Record {
	t.Helper()
	_, out := runNativeHost(t, g, mode, req, svc)
	return out
}
func runNativeHost(t *testing.T, g *p.Compiled, mode p.AssertionMode, req p.Record, svc any) (*p.Host, p.Record) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	t.Cleanup(cancel)
	h := p.NewHost(ctx, p.HostOptions{Assertions: mode, OnBackgroundError: func(err error, src p.BackgroundErrorSource) error {
		t.Errorf("background %v: %v", src, err)
		return nil
	}})
	c := h.Run(g, req, svc)
	t.Cleanup(func() {
		if err := h.Cancel(c); err != nil {
			t.Error(err)
		}
		if err := h.Close(); err != nil {
			t.Error(err)
		}
		h.DrainBackground()
	})
	out, err := c.Wait()
	if err != nil {
		t.Fatal(err)
	}
	return h, out
}
func mockResponse(status int, body string) *httpx.Response {
	return &httpx.Response{Status: status, Headers: httpx.NewHeaders([]httpx.HeaderLine{{Name: "content-type", Value: "application/json"}}), Body: io.NopCloser(strings.NewReader(body))}
}
func TestGatewayStageHTTP(t *testing.T) {
	r := testRealm(t)
	g := pluginGraph(t, r, `
 let first;
 const before=pass("before",(r,s)=>{first=s.services;check(!("ws" in first)&&!("capture" in first.http),"unexpected optional keys");return s.next(r)});
 const inspect=pass("inspect",async(r,s)=>{
  check(first===s.services,"services changed");check(r["outbound.http.body"].value.id===7,"request body");
  const t=performance.now(),out=await s.next(r),dial=out["outbound.dialStartedAt"];
  check(Object.keys(out).join() === "outbound.http.response,outbound.dialStartedAt","response keys "+Object.keys(out));
  check(dial>=t&&dial<=performance.now(),"wrong clock "+[t,dial,performance.now()]);
  check(!("outbound.http.raw" in out)&&!("outbound.http.framed" in out),"unexpected fields");
  const b=out["outbound.http.response"];if(b.ok)check(P.isStream(b.value.body)&&[200,403].includes(b.value.head.status),"response stream");else check(b.error.kind==="transport"&&H.isFailoverTransportError(b.error.error),"raw failure");return out
 });
 check(!("readHttpResponseStage" in U),"unexpected reader");
 return compile(pipeline([before,decode,build,inspect,U.sendHttpStage]))`)
	stageModes(t, func(t *testing.T, m p.AssertionMode) {
		for _, code := range []int{200, 403, 0} {
			svc := &core.UpstreamServices{Fetcher: func(*shared.UpstreamSnapshot) httpx.Fetcher {
				return func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
					if code == 0 {
						return nil, httpx.NewTransportError(errors.New("offline"))
					}
					return mockResponse(code, `{"data":[]}`), nil
				}
			}}
			out := runNative(t, g, m, gatewayRequest(object("id", 7)), svc)
			res := core.Response.Get(out)
			if res.OK() != (code == 200) {
				t.Fatal(code, res.Err)
			}
			if code == 200 && asArray(asObject(res.Value.Body).Field("data")) == nil {
				t.Fatal(res)
			}
			if code == 403 {
				failure := core.OperationErrorOf(res)
				if failure.Kind != core.FailureRaw || failure.Head.Status != code || failure.Body.Kind != common.BodyJSON {
					t.Fatal(failure)
				}
			}
			if code == 0 && core.OperationErrorOf(res).Kind != core.FailureTransport {
				t.Fatal(res.Err)
			}
		}
	})
}
func TestGatewayStageTerminal(t *testing.T) {
	r := testRealm(t)
	g := pluginGraph(t, r, `
 let parent;
 const step=defineStep({name:"override",services:{provides:service()},execute(r,s){parent=s.services;return s.next(r,{services:{extra:42}})}});
 const terminal=defineTerminal({name:"end",services:service(),request:{upstream:required(),payload:required()},response:{"outbound.http.response":required()},async execute(r,s){
  const svc=s.services;check(svc.extra===42&&!("extra" in parent)&&svc.http===parent.http,"overlay");
  s.detach(async services=>check(services===svc,"worker services"));
  const f=svc.http.fetcher(r.upstream),controller=new AbortController();
  if(r.payload.code===-1)controller.abort("stop");
  try{
   const res=await f("https://mock.test/",{signal:controller.signal});check(res instanceof Response,"fetch response");
   const body=createStream(s,async function*(producer){check(producer.services===svc,"producer services");for await(const chunk of res.body)yield ok(chunk)});
   return {"outbound.http.response":carryResources(ok({head:{status:res.status,headers:[...res.headers]},body}),body)}
  }catch(e){if(e==="stop")return {"outbound.http.response":err({kind:"aborted",reason:e})};check(H.isFailoverTransportError(e),"bad error "+e);return {"outbound.http.response":err({kind:"transport",error:e})}}
 }});
 const target=pipeline([terminal],req,{"outbound.http.response":required});
 const branch=defineBranch({name:"branch",request:{},to:{end:{}},execute(r,s){check(s.services.extra===42,"branch");return s.to.end(r)}}).to({end:target});
 return compile(pipeline([decode,step,branch]))`)
	stageModes(t, func(t *testing.T, m p.AssertionMode) {
		for _, code := range []int{200, 401, 0, -1} {
			svc := &core.UpstreamServices{Fetcher: func(*shared.UpstreamSnapshot) httpx.Fetcher {
				return func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
					if code < 0 {
						t.Error("called aborted fetch")
					}
					if code == 0 {
						return nil, httpx.NewTransportError(errors.New("offline"))
					}
					return mockResponse(code, `{"data":[]}`), nil
				}
			}}
			out := runNative(t, g, m, gatewayRequest(object("code", code)), svc)
			res := core.Response.Get(out)
			if res.OK() != (code == 200) {
				t.Fatal(code, res.Err)
			}
			if !res.OK() {
				f := core.OperationErrorOf(res)
				if code == -1 && f.Kind != core.FailureAborted || code == 0 && f.Kind != core.FailureTransport || code == 401 && (f.Head == nil || f.Head.Status != 401) {
					t.Fatal(code, f)
				}
			}
		}
	})
}

func TestGatewayStageFramed(t *testing.T) {
	g := pluginGraph(t, testRealm(t), `
 const field="outbound.http.response";
 const end=defineTerminal({name:"http",request:{payload:required()},response:{[field]:required()},execute(r,s){
   const code=r.payload.code,head={status:code||200,headers:[["content-type",code===200?"text/event-stream":"text/plain"]]};
   const failure={kind:"transport",error:new H.HttpTransportError(new Error("offline"))};
   if(code===-1)return {[field]:err({kind:"aborted",reason:"stop"})};
   if(code===0)return {[field]:err(failure)};
   const src=createStream(s,async function*(){if(code===200)yield ok("data: hello\n\n");yield ok(code===409?"bad":"fail")});
   const body=P.transformStream(s,src,(data,out)=>data==="fail"?out.fail(failure):out.emit(new TextEncoder().encode(data)));
   return {[field]:carryResources(ok({head,body}),body)}
 }});
 return compile(pipeline([native.read,native.convert,pass("through"),end],req,{[native.field]:required}))`,
		object("read", core.ReadHTTPResponseStage, "convert", responseKey(outboundHTTPResponse, core.OutboundHTTPRaw), "field", core.OutboundHTTPFramed.Name()))
	stageModes(t, func(t *testing.T, m p.AssertionMode) {
		for _, code := range []int{200, 409, 201, 0, -1} {
			h, out := runNativeHost(t, g, m, gatewayRequest(object("code", code)), &core.UpstreamServices{})
			f := core.OutboundHTTPFramed.Get(out)
			switch code {
			case 200:
				if f.Value.Events == nil {
					t.Fatal(f)
				}
				reader, err := f.Value.Events.Open(h)
				if err != nil {
					t.Fatal(err)
				}
				n := 0
				for item, err := range reader.All() {
					if err != nil {
						t.Fatal(err)
					}
					n++
					if n == 1 && item.Value.Data != "hello" || n == 2 && (item.OK() || item.Err.(*core.TransportFailure).Kind != core.FailureTransport) {
						t.Fatal(item)
					}
				}
				if n != 2 {
					t.Fatal(n)
				}
			case 409:
				if f.Value.Body.Text != "bad" || f.Value.Head.Status != 409 {
					t.Fatal(f)
				}
			case 201:
				if f.Value.Failure == nil || f.Value.Failure.Kind != core.FailureTransport {
					t.Fatal(f)
				}
			default:
				failure, ok := f.Err.(*core.TransportFailure)
				if !ok || code == 0 && failure.Kind != core.FailureTransport || code < 0 && failure.Kind != core.FailureAborted {
					t.Fatal(f)
				}
			}
		}
	})
}

func TestGatewayStageAdditionalResource(t *testing.T) {
	g := pluginGraph(t, testRealm(t), `
 const wrap=pass("wrap",async(r,s)=>{
  const out=await s.next(r);
  carryResources(out.response,createStream(s,async function*(){yield ok("extra")}));
  return out
 });
 const end=defineTerminal({name:"end",response:{response:required()},execute(){return {response:ok({head:{status:200,headers:[]},body:{}})}}});
 return compile(pipeline([wrap,end]))`)
	stageModes(t, func(t *testing.T, m p.AssertionMode) {
		if m == p.AssertAlways {
			// The declaration is deliberately not reachable through the response.
			// In assertion mode its presence must be diagnosed, not silently lost.
			h := p.NewHost(t.Context(), p.HostOptions{Assertions: m})
			defer h.Close()
			call := h.Run(g, gatewayRequest(object()), &core.UpstreamServices{})
			defer h.Cancel(call)
			if _, err := call.Wait(); err == nil || !strings.Contains(err.Error(), "Carried resource not found inside value") {
				t.Fatal(err)
			}
			return
		}
		h, out := runNativeHost(t, g, m, gatewayRequest(object()), &core.UpstreamServices{})
		resources := p.ResourcesIn(core.Response.Get(out))
		if len(resources) != 1 {
			t.Fatal(resources)
		}
		stream, _ := p.AsStream[any](resources[0])
		reader, err := stream.Open(h)
		if err != nil {
			t.Fatal(err)
		}
		item, ok, err := reader.Next()
		if !ok || item.Value != "extra" || err != nil {
			t.Fatal(item, err)
		}
		if err := reader.Discard(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestGatewayStageCallbackRejection(t *testing.T) {
	native := p.MustTerminal(p.TerminalDef{Name: "opaque", Request: p.Spec{core.Payload.Required()}, Response: p.Spec{core.Response.Required()}, Execute: func(_ context.Context, r p.Record, _ *p.StageScope) (p.Record, error) {
		var body any = object("next", true)
		if asObject(core.Payload.Get(r)).Field("reject") == true {
			body = struct{}{}
		}
		return p.NewRecord(core.Response.Of(core.OperationOK(core.ResponseHead{Status: 200}, body))), nil
	}})
	g := pluginGraph(t, testRealm(t), `
 const step=defineStep({name:"forward",shortCircuit:{response:required()},async execute(r,s){
  const call=s.next(r);
  try{return await call}catch(e){
   s.cancel(call);
   check(e.message.includes("unsupported plugin bridge value"),"unexpected rejection "+e);
   return {response:ok({head:{status:200,headers:[]},body:{rejected:true}})}
  }
 }});
 return compile(pipeline([step,native]))`, native)
	stageModes(t, func(t *testing.T, m p.AssertionMode) {
		for _, tc := range []struct {
			reject bool
			field  string
		}{{true, "rejected"}, {false, "next"}} {
			res := core.Response.Get(runNative(t, g, m, gatewayRequest(object("reject", tc.reject)), &core.UpstreamServices{}))
			if !res.OK() || asObject(res.Value.Body).Field(tc.field) != true {
				t.Fatal(res)
			}
		}
	})
}

func TestGatewayStageTransportReferenceLifetime(t *testing.T) {
	g := pluginGraph(t, testRealm(t), `
 const observe=pass("observe", async(r,s)=>{
  const entries=[],set=Map.prototype.set;
  Map.prototype.set=function(k,v){if(v instanceof Error)entries.push([this,k,v]);return set.call(this,k,v)};
  try{
   const out=await s.next(r),failure=out["outbound.http.response"].error.error;
   check(!entries.some(([map,key,v])=>v===failure&&map.has(key)),"transport error retained by stage");
   return out
  }finally{Map.prototype.set=set}
 });
 return compile(pipeline([decode,build,observe,U.sendHttpStage]))`)
	stageModes(t, func(t *testing.T, m p.AssertionMode) {
		svc := &core.UpstreamServices{Fetcher: func(*shared.UpstreamSnapshot) httpx.Fetcher {
			return func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
				return nil, httpx.NewTransportError(errors.New("offline"))
			}
		}}
		result := core.Response.Get(runNative(t, g, m, gatewayRequest(object()), svc))
		if result.OK() || core.OperationErrorOf(result).Kind != core.FailureTransport {
			t.Fatal(result)
		}
	})
}

func TestGatewayStageRequestResource(t *testing.T) {
	native := p.MustTerminal(p.TerminalDef{Name: "consume", Request: p.Spec{core.Payload.Required()}, Response: p.Spec{core.Response.Required()}, Execute: func(_ context.Context, r p.Record, s *p.StageScope) (p.Record, error) {
		items := p.ResourcesIn(core.Payload.Get(r))
		if len(items) != 1 {
			return p.Record{}, errors.New("no request resource")
		}
		if err := s.Discard(items[0]); err != nil {
			return p.Record{}, err
		}
		return p.NewRecord(core.Response.Of(core.OperationOK(core.ResponseHead{Status: 200}, object()))), nil
	}})
	g := pluginGraph(t, testRealm(t), `
 const add=pass("attach",(r,s)=>{
  carryResources(r.payload,createStream(s,async function*(){}));
  return s.next(r)
 });
 return compile(pipeline([add,native]))`, native)
	stageModes(t, func(t *testing.T, m p.AssertionMode) {
		h := p.NewHost(t.Context(), p.HostOptions{Assertions: m})
		defer h.Close()
		call := h.Run(g, gatewayRequest(object()), &core.UpstreamServices{})
		defer h.Cancel(call)
		_, err := call.Wait()
		if m == p.AssertAlways {
			// The extra resource is declared but not reachable from the payload.
			if err == nil || !strings.Contains(err.Error(), "Carried resource not found inside value") {
				t.Fatal(err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
	})
}
