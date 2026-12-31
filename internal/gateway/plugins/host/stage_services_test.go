package host

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	dp "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

type stageFiles struct{ platform.FileStore }

func (stageFiles) Get(context.Context, string) ([]byte, error) { return []byte("files"), nil }
func (stageFiles) GetStream(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("files")), nil
}

type stageImage struct{}

func (stageImage) CompressToWebP(_ context.Context, data []byte, _ *platform.ImageSize) ([]byte, error) {
	return data, nil
}

type stageRetention struct{ armed bool }

func (r *stageRetention) Arm()                    { r.armed = true }
func (r *stageRetention) Disarm()                 { r.armed = false }
func (r *stageRetention) ForegroundAborted() bool { return r.armed }

type stageCapture struct {
	core.CaptureRecorder
	status   int
	data     string
	finished bool
}

func (c *stageCapture) RecordResponse(head core.ResponseHead) { c.status = head.Status }
func (c *stageCapture) RecordChunk(b []byte)                  { c.data += string(b) }
func (c *stageCapture) Finish()                               { c.finished = true }

func TestGatewayStageServices(t *testing.T) {
	db := initRepoFixture(t)
	r := testRealm(t)
	graph := pluginGraph(t, r, `
 const inspect=defineTerminal({name:"inspect",request:{upstream:required()},response:{response:required()},async execute(r,s){
  const v=s.services;
  check(v.auth.apiKey.id==="fixture"&&v.auth.upstreamIds[0]==="mock","auth");
  check(v.startedAt===12345&&v.runtimeLocation==="local"&&v.dump===null,"gateway fields");
  check(v.clientSignal.aborted&&v.clientSignal.reason.message==="client gone","signal");
  check(typeof v.repo.upstreams.getById==="function"&&await v.repo.upstreams.getById("missing")===null,"repo");
  check(v.gatewayRepo===v.gatewayRepo&&(await v.gatewayRepo.upstreams.listIds()).length===0,"gatewayRepo");
  check(!v.ws.activeGeneration("mock")&&typeof v.gracefulInterrupt.register==="function","socket");
  check((await v.imageProcessor.compressToWebp(new Uint8Array([9])))[0]===9,"image");
  check((await v.fileStore.get("a",{offset:1,length:2})).toHex()==="696c","files");
  const res=await v.externalResourceFetcher(new URL("https://mock.test/"));check(await res.text()==="external","external");
  check(await v.responsesSession.lookupLongestPrefix("mock",["no"],1)===null,"session");
  const session=v.localWebSearch.createSession({apiKeyId:"fixture"});
  check(session.pageCache.size===0&&session.repo===v.gatewayRepo,"search");
  const child=v.subRequestServices();
  check(child.auth.apiKey.id==="fixture"&&!("ws" in child)&&!("gracefulInterrupt" in child)&&child.dump===null,"subrequest");
  const retention=v.attemptRetention;
  retention.arm();check(retention.foregroundAborted,"arm");retention.disarm();check(!retention.foregroundAborted,"disarm");
  const capture=v.http.capture({upstreamId:"mock",method:"POST",url:"https://mock.test/",headers:[],body:new Uint8Array([42])});
  capture.recordResponse({status:201,headers:[]});capture.recordChunk(new Uint8Array([65]));capture.finish();
  return {response:ok({head:{status:200,headers:[]},body:{data:[]}})}
 }});
 return compile(pipeline([inspect]))`)
	stageModes(t, func(t *testing.T, mode p.AssertionMode) {
		ctx, cancel := context.WithCancelCause(t.Context())
		cancel(errors.New("client gone"))
		c := &stageCapture{}
		svc := dp.NewGatewayServices(dp.GatewayServicesOptions{ClientSignal: ctx, StartedAt: time.UnixMilli(12345), RuntimeLocation: "local",
			Auth:                    &dp.GatewayAuth{APIKey: &repo.APIKey{ID: "fixture"}, UpstreamIDs: []string{"mock"}},
			Bindings:                &gw.Bindings{Repo: db, FileStore: stageFiles{}, ImageProcessor: stageImage{}},
			ExternalResourceFetcher: func(context.Context, *weburl.URL) (*httpx.Response, error) { return mockResponse(200, "external"), nil },
			OutboundWebSocket:       dp.NewOutboundWebSocketSlot(nil, time.Now),
			GracefulInterrupt:       &core.GracefulInterruptController{},
			HTTPCapture: func(req core.CaptureRequest) core.CaptureRecorder {
				if string(req.Bytes) != "*" || req.UpstreamID != "mock" {
					t.Error(req)
				}
				return c
			},
		})
		svc.AttemptRetention = &stageRetention{}
		runNative(t, graph, mode, gatewayRequest(object()), svc)
		if !c.finished || c.status != 201 || c.data != "A" {
			t.Fatal(c)
		}
	})
}

func TestGatewayStageFetchAbort(t *testing.T) {
	realm := testRealm(t)
	g := pluginGraph(t, realm, `
 const end=defineTerminal({name:"abort",request:{upstream:required()},response:{response:required()},async execute(r,s){
  const controller=new AbortController();
  const res=await s.services.http.fetcher(r.upstream)("https://example.test/",{signal:controller.signal});
  const pending=res.body.getReader().read(); controller.abort("stop");
  try{await pending;throw Error("read resolved")}catch(e){check(e==="stop","abort reason "+e)}
  return {response:err({kind:"aborted",reason:"stop"})}
 }});
 return compile(pipeline([end]))`)
	stageModes(t, func(t *testing.T, mode p.AssertionMode) {
		closed := make(chan struct{})
		svc := &core.UpstreamServices{Fetcher: func(*shared.UpstreamSnapshot) httpx.Fetcher {
			return func(ctx context.Context, _ string, _ httpx.FetchInit) (*httpx.Response, error) {
				reader, writer := io.Pipe()
				context.AfterFunc(ctx, func() { writer.CloseWithError(context.Cause(ctx)); close(closed) })
				return &httpx.Response{Status: 200, Headers: httpx.NewHeaders(nil), Body: reader}, nil
			}
		}}
		res := core.Response.Get(runNative(t, g, mode, gatewayRequest(object()), svc))
		if res.OK() || core.OperationErrorOf(res).Kind != core.FailureAborted {
			t.Fatal(res)
		}
		select {
		case <-closed:
		case <-time.After(2 * time.Second):
			t.Fatal("upstream remained open")
		}
	})
}

func TestGatewayStageChildServices(t *testing.T) {
	graph := pluginGraph(t, testRealm(t), `
 const child=compile(pipeline([decode,build,U.sendHttpStage]));
 return compile(pipeline([defineTerminal({name:"parent",request:{...Object.fromEntries(Object.keys(req).map(k=>[k,required()]))},response:{response:required()},async execute(r,s){
  const call=s.run(child,r,s.services.subRequestServices());
  try{return {response:(await call).response}}finally{s.cancel(call)}
 }})]))`)
	stageModes(t, func(t *testing.T, m p.AssertionMode) {
		svc := &dp.GatewayServices{}
		svc.Fetcher = func(*shared.UpstreamSnapshot) httpx.Fetcher { panic("used parent") }
		svc.SubRequestServices = func() *dp.GatewayServices {
			child := &dp.GatewayServices{}
			child.Fetcher = func(*shared.UpstreamSnapshot) httpx.Fetcher {
				return func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
					return mockResponse(200, `{"data":[]}`), nil
				}
			}
			return child
		}
		if result := core.Response.Get(runNative(t, graph, m, gatewayRequest(object()), svc)); !result.OK() {
			t.Fatal(result.Err)
		}
	})
}

func TestGatewayStageOverlayTransport(t *testing.T) {
	graph := pluginGraph(t, testRealm(t), `
 const step=defineStep({name:"override",services:{provides:service()},execute(r,s){
  return s.next(r,{services:{http:{fetcher:u=>async(url,init)=>{
   check(init.signal instanceof AbortSignal,"signal");
   return s.services.http.fetcher(u)(url,init)
  }}}})
 }});
 return compile(pipeline([decode,build,step,U.sendHttpStage]))`)
	stageModes(t, func(t *testing.T, m p.AssertionMode) {
		svc := &core.UpstreamServices{Fetcher: func(*shared.UpstreamSnapshot) httpx.Fetcher {
			return func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
				return nil, httpx.NewTransportError(errors.New("offline"))
			}
		}}
		result := core.Response.Get(runNative(t, graph, m, gatewayRequest(object()), svc))
		if result.OK() || core.OperationErrorOf(result).Kind != core.FailureTransport {
			t.Fatalf("got %v", result)
		}
	})
}

func TestGatewayStageNativeOverrides(t *testing.T) {
	native := p.MustTerminal(p.TerminalDef{Name: "native", Request: p.Spec{core.Upstream.Required()}, Response: p.Spec{core.Response.Required()}, Execute: func(ctx context.Context, req p.Record, scope *p.StageScope) (p.Record, error) {
		services := core.ServicesOf(scope)
		attempt := services.AttemptRetention
		attempt.Arm()
		if !attempt.ForegroundAborted() {
			t.Error("not armed")
		}
		attempt.Disarm()
		if attempt.ForegroundAborted() {
			t.Error("still armed")
		}
		img, err := services.ImageProcessor.CompressToWebP(ctx, []byte{4}, &platform.ImageSize{Width: 3})
		if err != nil || string(img) != "\x07" {
			t.Error(img, err)
		}
		img, err = services.ImageProcessor.CompressToWebP(ctx, []byte{5}, nil)
		if err != nil || string(img) != "\x05" {
			t.Error(img, err)
		}
		store := services.ResponsesSession
		record, err := store.LookupLongestPrefix(ctx, "mock", []string{"hash"}, 0)
		if err != nil || record == nil || record.PrefixHash != "hash" || record.ResponseID != "match" {
			t.Error(record, err)
		}
		ws := services.WebSocket
		if n, ok := ws.ActiveGeneration("k"); !ok || n != 7 {
			t.Error(n, ok)
		}
		ws.SetState(7, record)
		if ws.PeekState("k") != record {
			t.Error("lost opaque socket state")
		}
		w, err := ws.Acquire(ctx, core.WebSocketRequest{Upstream: core.Upstream.Get(req), ConnectionKey: "k", Op: core.OpenAIResponses})
		if err != nil {
			return p.Record{}, err
		}
		if !w.Connection.IsOpen() {
			t.Error("socket closed")
		}
		if err := w.Connection.SendText(ctx, "hello"); err != nil {
			return p.Record{}, err
		}
		msg, err := w.Connection.Read(ctx)
		if err != nil || msg.Text != "hello" {
			t.Error(msg, err)
		}
		w.Discard(nil)
		select {
		case <-w.Connection.Closed():
		case <-ctx.Done():
			return p.Record{}, ctx.Err()
		}
		rec := services.Capture(core.CaptureRequest{UpstreamID: "mock", Bytes: []byte{1}})
		rec.RecordResponse(core.ResponseHead{Status: 200})
		rec.RecordChunk([]byte{2})
		rec.Finish()
		return p.NewRecord(core.Response.Of(core.OperationOK(core.ResponseHead{Status: 200}, object()))), nil
	}})
	g := pluginGraph(t, testRealm(t), `
 const wrap=defineStep({name:"wrap",services:{provides:service()},async execute(r,s){
  let state,armed=false,log=[];
  const ws={
   activeGeneration:()=>7,setState:(g,v)=>{state=v},peekState:()=>state,
   async acquire({signal,upstream}){
    check(signal instanceof AbortSignal&&upstream.id==="mock","bad socket request");
    let sink;const {promise,resolve}=Promise.withResolvers();
    return {reused:true,connection:{closed:promise,isOpen:true,responseHeaders:[],
      readable:new ReadableStream({start(c){sink=c}}),sendText:text=>sink.enqueue({kind:"text",text})},
     discard(){sink.close();resolve({code:1000})}}
   }
  };
  const out=await s.next(r,{services:{ws,
   http:{...s.services.http,capture:input=>{log.push(input.body[0]);return {recordResponse:h=>log.push(h.status),recordChunk:b=>log.push(b[0]),finish:()=>log.push("end")}}},
   attemptRetention:{arm(){armed=true},disarm(){armed=false},get foregroundAborted(){return armed}},
   imageProcessor:{compressToWebp:(b,size)=>size===null?b:new Uint8Array([b[0]+size.width])},
   responsesSession:{lookupLongestPrefix:async(id,[hash])=>({prefixHash:hash,responseId:"match",expiresAt:56})}
  }});
  check(String(log)==="1,200,2,end","capture");
  return out
 }});
 return compile(pipeline([wrap,native]))`, native)
	stageModes(t, func(t *testing.T, m p.AssertionMode) {
		runNative(t, g, m, gatewayRequest(object()), &core.UpstreamServices{})
	})
}

func TestGatewayStageChildServiceCopy(t *testing.T) {
	native := p.MustTerminal(p.TerminalDef{Name: "inspect", Request: p.Spec{}, Response: p.Spec{core.Response.Required()}, Execute: func(ctx context.Context, _ p.Record, scope *p.StageScope) (p.Record, error) {
		s := scope.Services().(*dp.GatewayServices)
		if s.StartedAt.UnixMilli() != 27 || s.OnRetained != nil || s.WebSocket != nil || s.GracefulInterrupt != nil {
			t.Error("child inherited parent services")
		}
		data, err := s.FileStore.Get(ctx, "doc")
		if err != nil || string(data) != "A" {
			t.Errorf("child overlay: %q %v", data, err)
		}
		return p.NewRecord(core.Response.Of(core.OperationOK(core.ResponseHead{Status: 200}, object()))), nil
	}})
	g := pluginGraph(t, testRealm(t), `
 const child=compile(pipeline([native]));
 return compile(pipeline([defineTerminal({name:"parent",request:Object.fromEntries(Object.keys(req).map(k=>[k,required()])),response:{response:required()},async execute(r,s){
  const svc={...s.services.subRequestServices(),fileStore:{get:async()=>new Uint8Array([65])}};
  const call=s.run(child,r,svc);
  try{return await call}finally{s.cancel(call)}
 }})]))`, native)
	stageModes(t, func(t *testing.T, m p.AssertionMode) {
		s := &dp.GatewayServices{OnRetained: func() func() { return func() {} }, SubRequestServices: func() *dp.GatewayServices { return &dp.GatewayServices{StartedAt: time.UnixMilli(27)} }}
		runNative(t, g, m, gatewayRequest(object()), s)
	})
}

func TestGatewayStageBodyReader(t *testing.T) {
	g := pluginGraph(t, testRealm(t), `
 const end=defineTerminal({name:"upload",request:{upstream:required()},response:{response:required()},async execute(r,s){
  const init={method:"POST",redirect:"manual",body:{contentLength:2,open(){return new Response(new Uint8Array([1,2])).body}}};
  const response=await s.services.http.fetcher(r.upstream)("https://mock.test/",init);
  check(await response.text()==="done","response");
  const capture=s.services.http.capture({upstreamId:"a",url:"https://mock.test",method:"POST",headers:[],body:init.body.open()});
  capture.finish();
  check((await new Response(await s.services.fileStore.getStream("k",{offset:1,length:2})).text())==="il","range");
  for(const length of [0,1]){
   const reader=(await s.services.fileStore.getStream("k",{offset:1,length})).getReader();
   if(length)check((await reader.read()).value[0]===105,"range byte");
   check(await Promise.race([reader.closed.then(()=>true),Promise.resolve().then(()=>false)]),"range closed");
   check((await reader.read()).done,"range end")
  }
  return {response:ok({head:{status:200,headers:[]},body:{}})}
 }});
 return compile(pipeline([end]))`)
	stageModes(t, func(t *testing.T, m p.AssertionMode) {
		var capture *core.CaptureStream
		svc := &core.UpstreamServices{FileStore: stageReadOnly{}, Capture: func(r core.CaptureRequest) core.CaptureRecorder { capture = r.Stream; return &stageCapture{} }, Fetcher: func(*shared.UpstreamSnapshot) httpx.Fetcher {
			return func(ctx context.Context, url string, init httpx.FetchInit) (*httpx.Response, error) {
				data, err := httpx.ReadReplayableBody(ctx, init.Body)
				if err != nil || string(data) != "\x01\x02" || init.Redirect != httpx.RedirectManual {
					t.Error("upload", data, err, init.Redirect)
				}
				return mockResponse(200, "done"), nil
			}
		}}
		runNative(t, g, m, gatewayRequest(object()), svc)
		if capture == nil {
			t.Fatal("missing capture")
		}
		body := capture.Open()
		defer body.Close()
		data, err := io.ReadAll(body)
		if err != nil || string(data) != "\x01\x02" {
			t.Error(data, err)
		}
	})
}

type stageReadOnly struct{}

func (stageReadOnly) Get(ctx context.Context, key string) ([]byte, error) {
	return stageFiles{}.Get(ctx, key)
}
func (stageReadOnly) GetStream(ctx context.Context, key string) (io.ReadCloser, error) {
	return stageFiles{}.GetStream(ctx, key)
}

func TestGatewayStageTransportDetails(t *testing.T) {
	graph := pluginGraph(t, testRealm(t), `
 return compile(pipeline([defineTerminal({name:"errors",request:{upstream:required()},response:{response:required()},async execute(r,s){
  const fetch=s.services.http.fetcher(r.upstream);
  const e=await fetch("https://mock.test/").catch(e=>e);
  check(e instanceof AggregateError && e.message==="offline" && e.errors.length===2,"aggregate "+e);
  const [dial,timeout]=e.errors;
  check(dial.name==="ProxyDialError"&&dial.stage==="tcp-connect"&&dial.cause.message==="refused","dial");
  check(timeout.name==="OAuthRefreshTimeoutError"&&timeout.timeoutMs===123,"timeout");
  check(H.isFailoverTransportError(e)&&e.cause.message==="reason","failover");
  return {response:err({kind:"transport",error:e})}
 }})]))`)
	stageModes(t, func(t *testing.T, m p.AssertionMode) {
		svc := &core.UpstreamServices{Fetcher: func(*shared.UpstreamSnapshot) httpx.Fetcher {
			return func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
				return nil, &httpx.AggregateError{Message: "offline", Cause: errors.New("reason"), Errors: []error{
					&proxy.DialError{Stage: proxy.StageTCPConnect, Message: "connect", Cause: errors.New("refused")},
					&core.OAuthRefreshTimeoutError{TimeoutMs: 123},
				}}
			}
		}}
		res := core.Response.Get(runNative(t, graph, m, gatewayRequest(object()), svc))
		if res.OK() || !httpx.IsFailoverTransportError(core.OperationErrorOf(res).Cause) {
			t.Fatal(res)
		}
	})
}

func TestGatewayStageNativeGatewayOverlay(t *testing.T) {
	native := p.MustTerminal(p.TerminalDef{Name: "inspect", Request: p.Spec{core.Upstream.Required()}, Response: p.Spec{core.Response.Required()}, Execute: func(ctx context.Context, req p.Record, s *p.StageScope) (p.Record, error) {
		v := s.Services().(*dp.GatewayServices)
		if v.Dump != nil || v.RuntimeLocation != "test" || v.StartedAt.UnixMilli() != 42 || context.Cause(v.ClientSignal) == nil || context.Cause(v.ClientSignal).Error() != "client gone" || v.OnRetained != nil {
			t.Error("gateway overrides lost")
		}
		u, _ := weburl.Parse("https://mock.test/")
		if v.ExternalResourceFetcher == nil {
			return p.Record{}, errors.New("missing external fetcher")
		}
		res, err := v.ExternalResourceFetcher(ctx, u)
		if err != nil {
			return p.Record{}, err
		}
		b, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || string(b) != "mock.test" {
			t.Errorf("external: %q %v", b, err)
		}
		f := v.Fetcher(core.Upstream.Get(req))
		for i := 0; i < 2; i++ {
			resp, err := f(ctx, u.String(), httpx.FetchInit{Method: "GET"})
			if err != nil {
				return p.Record{}, err
			}
			if resp.Status != 201+i {
				t.Error("factory reset", resp.Status)
			}
		}
		return p.NewRecord(core.Response.Of(core.OperationOK(core.ResponseHead{Status: 200}, object()))), nil
	}})
	g := pluginGraph(t, testRealm(t), `
 const edit=defineStep({name:"edit",services:{provides:service()},execute(r,s){
  const c=new AbortController(); c.abort(new Error("client gone"));
  return s.next(r,{services:{dump:null,startedAt:42,runtimeLocation:"test",onClientDisconnectRetained:undefined,clientSignal:c.signal,
   externalResourceFetcher:async url=>new Response(url.hostname),
   http:{fetcher:()=>{let status=201;return async()=>new Response(null,{status:status++})}}
  }})
 }});
 return compile(pipeline([edit,native]))`, native)
	stageModes(t, func(t *testing.T, m p.AssertionMode) {
		svc := &dp.GatewayServices{Dump: &dump.DumpAccumulator{}, ClientSignal: t.Context(), OnRetained: func() func() { return func() {} }}
		runNative(t, g, m, gatewayRequest(object()), svc)
		if svc.Dump == nil || svc.ClientSignal.Err() != nil || svc.ExternalResourceFetcher != nil {
			t.Fatal("parent modified")
		}
	})
}
