package host

import (
	"context"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type upstreamServices interface{ Upstreams() *core.UpstreamServices }

type nativeServices struct{ source upstreamServices }
type childServices struct{ source upstreamServices }

func action(fn func()) callback {
	return func(context.Context, []any) (any, error) { fn(); return jsonx.Undefined, nil }
}

func captureBinding(capture core.Capture) callback {
	return func(ctx context.Context, a []any) (any, error) {
		o := asObject(a[0])
		data, _ := o.Field("body").([]byte)
		req := core.CaptureRequest{UpstreamID: textField(o, "upstreamId"), URL: textField(o, "url"), Method: textField(o, "method"), Headers: headers(o.Field("headers")), Bytes: data}
		if reader := obj(o, "body"); reader != nil {
			req.Stream = core.NewCaptureStream(&repoFileReader{fileUpload{ctx: ctx.(*callbackContext).Context, pull: reader.Field("read").(*Function)}, reader.Field("close").(*Function)})
		}
		rec := capture(req)
		return object("recordResponse", callback(func(_ context.Context, a []any) (any, error) {
			rec.RecordResponse(readHead(asObject(a[0])))
			return jsonx.Undefined, nil
		}),
			"recordChunk", callback(func(_ context.Context, a []any) (any, error) {
				rec.RecordChunk(a[0].([]byte))
				return jsonx.Undefined, nil
			}),
			"finish", action(rec.Finish), "cancel", callback(func(_ context.Context, a []any) (any, error) { rec.Cancel(reason(a)); return jsonx.Undefined, nil }),
			"fail", callback(func(_ context.Context, a []any) (any, error) { rec.Fail(asError(a[0])); return jsonx.Undefined, nil })), nil
	}
}

func sessionBindings(store core.ResponsesSessionStore) *jsonx.Object {
	return object("prefixHasher", callback(func(context.Context, []any) (any, error) { return incrementalHasher(store.PrefixHasher()), nil }),
		"lookupLongestPrefix", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			now, _ := jsonx.ReadFinite(a[2])
			r, err := store.LookupLongestPrefix(ctx, str(a[0]), stringsOf(asArray(a[1])), now)
			if err != nil || r == nil {
				return nil, err
			}
			return object("prefixHash", r.PrefixHash, "responseId", r.ResponseID, "expiresAt", r.ExpiresAt), nil
		}),
		"upsert", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			o := asObject(a[0])
			expires, _ := jsonx.ReadFinite(o.Field("expiresAt"))
			return jsonx.Undefined, store.Upsert(ctx, core.ResponsesSessionRecord{UpstreamID: textField(o, "upstreamId"), PrefixHash: textField(o, "prefixHash"), ResponseID: textField(o, "responseId"), ParentPrefixHash: optional(o, "parentPrefixHash"), ExpiresAt: expires})
		}),
		"deleteAncestors", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return store.DeleteAncestors(ctx, str(a[0]), str(a[1]))
		}))
}
func socketBindings(ws core.UpstreamWebSocketService) *jsonx.Object {
	return object("peekState", callback(func(_ context.Context, a []any) (any, error) {
		v := ws.PeekState(str(a[0]))
		if state, ok := v.(*core.ResponsesConnectionState); ok {
			return goHandle{state}, nil
		}
		return v, nil
	}),
		"activeGeneration", callback(func(_ context.Context, a []any) (any, error) {
			n, ok := ws.ActiveGeneration(str(a[0]))
			if !ok {
				return nil, nil
			}
			return n, nil
		}),
		"setState", callback(func(_ context.Context, a []any) (any, error) {
			v := a[1]
			if handle, ok := v.(goHandle); ok {
				v = handle.value
			}
			ws.SetState(int64(integer(a[0])), v)
			return jsonx.Undefined, nil
		}),
		"clearState", callback(func(_ context.Context, a []any) (any, error) { ws.ClearState(str(a[0])); return jsonx.Undefined, nil }),
		"discardActive", asyncCallback(func(_ context.Context, a []any) (any, error) {
			ws.DiscardActive(str(a[0]), reason(a[1:]))
			return jsonx.Undefined, nil
		}),
		"isHttpFallbackCoolingDown", callback(func(_ context.Context, a []any) (any, error) { return ws.IsHTTPFallbackCoolingDown(str(a[0])), nil }),
		"markHttpFallbackCooldown", callback(func(_ context.Context, a []any) (any, error) {
			ms, _ := jsonx.ReadFinite(a[1])
			ws.MarkHTTPFallbackCooldown(str(a[0]), time.Duration(ms*float64(time.Millisecond)))
			return jsonx.Undefined, nil
		}),
		"acquire", asyncCallback(func(_ context.Context, a []any) (any, error) {
			o := asObject(a[0])
			ctx := a[1].(goHandle).value.(context.Context)
			w, err := ws.Acquire(ctx, core.WebSocketRequest{Upstream: readSnapshot(obj(o, "upstream")), Op: core.ProtocolOp(textField(o, "op")), ConnectionKey: textField(o, "connectionKey"), URL: textField(o, "url"), Headers: headers(o.Field("headers"))})
			if err != nil {
				return nil, err
			}
			return object("connection", socketClient(w.Connection), "reused", w.Reused, "discard", asyncCallback(func(_ context.Context, a []any) (any, error) { w.Discard(reason(a)); return jsonx.Undefined, nil })), nil
		}))
}
func (r *realm) serviceBindingsFor(source upstreamServices) *jsonx.Object {
	s := source.Upstreams()
	factory := s.Fetcher
	http := object("fetcher", callback(func(_ context.Context, a []any) (any, error) {
		return fetcher(factory(readSnapshot(asObject(a[0])))), nil
	}))
	if s.Capture != nil {
		http.Set("capture", captureBinding(s.Capture))
	}
	out := object("http", http, "repo", runtimeRepo(s.Repo))
	if x := s.AttemptRetention; x != nil {
		out.Set("attemptRetention", object("arm", action(x.Arm), "disarm", action(x.Disarm), "foregroundAborted", callback(func(context.Context, []any) (any, error) { return x.ForegroundAborted(), nil })))
	}
	if x := s.FileStore; x != nil {
		if files, ok := x.(platform.FileStore); ok {
			out.Set("fileStore", storage(files))
		} else {
			out.Set("fileStore", blobBindings(x))
		}
	}
	if x := s.ResponsesSession; x != nil {
		out.Set("responsesSession", sessionBindings(x))
	}
	if x := s.WebSocket; x != nil {
		out.Set("ws", socketBindings(x))
	}
	if x := s.GracefulInterrupt; x != nil {
		out.Set("gracefulInterrupt", object("register", callback(func(_ context.Context, a []any) (any, error) {
			return action(x.Register(func(c core.InterruptCallbacks) {
				_, err := CallSync(context.Background(), a[0], jsonx.Undefined, object("onAccepted", action(c.OnAccepted), "onRejected", action(c.OnRejected)))
				if err != nil {
					c.OnRejected()
				}
			})), nil
		})))
	}
	if x := s.ImageProcessor; x != nil {
		out.Set("imageProcessor", object("compressToWebp", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			var size *platform.ImageSize
			if len(a) > 1 && asObject(a[1]) != nil {
				d := dimensions(asObject(a[1]))
				size = &platform.ImageSize{Width: d.Width, Height: d.Height}
			}
			return x.CompressToWebP(ctx, a[0].([]byte), size)
		})))
	}
	r.gatewayBindingsFor(out, source)
	return out
}

// JS stages see the shallow service overlay by reference. Native HTTP stages
// use its fetcher, even when the override was supplied by a JS branch.
func overrideServices(base upstreamServices, o *jsonx.Object) upstreamServices {
	if handle, ok := o.Field("child").(goHandle); ok {
		base = handle.value.(upstreamServices)
	}
	next := *base.Upstreams()
	if f, ok := o.Field("fetcher").(*Function); ok {
		next.Fetcher = func(u *shared.UpstreamSnapshot) httpx.Fetcher {
			fetch, err := CallSync(context.Background(), f, jsonx.Undefined, snapshot(u))
			if err != nil {
				return func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) { return nil, err }
			}
			return bridgeFetcher(fetch, true)
		}
	}
	if o.Has("capture") {
		next.Capture = nil
		if capture, ok := o.Field("capture").(*Function); ok {
			next.Capture = jsCapture(capture)
		}
	}
	if o.Has("attemptRetention") {
		next.AttemptRetention = nil
		if v := obj(o, "attemptRetention"); v != nil {
			next.AttemptRetention = jsAttempt{v}
		}
	}
	if o.Has("responsesSession") {
		next.ResponsesSession = nil
		if v := obj(o, "responsesSession"); v != nil {
			next.ResponsesSession = jsSessions{v}
		}
	}
	if o.Has("gracefulInterrupt") {
		next.GracefulInterrupt = nil
		if v := obj(o, "gracefulInterrupt"); v != nil {
			next.GracefulInterrupt = jsInterrupt{v}
		}
	}
	if o.Has("ws") {
		next.WebSocket = nil
		if ws := obj(o, "ws"); ws != nil {
			next.WebSocket = jsSocketService{ws}
		}
	}
	if o.Has("imageProcessor") {
		next.ImageProcessor = nil
		if v := obj(o, "imageProcessor"); v != nil {
			next.ImageProcessor = jsImage{v}
		}
	}
	if o.Has("repo") {
		next.Repo = nil
		if obj(o, "repo") != nil {
			next.Repo = registryRepo(o)
		}
	}
	if file := obj(o, "fileStore"); file != nil {
		next.FileStore = repoFiles{jsBlobStore{file}}
	} else if o.Has("fileStore") {
		next.FileStore = nil
	}
	var service upstreamServices = &next
	if g, ok := base.(*common.GatewayServices); ok {
		cloned := *g
		cloned.UpstreamServices = next
		cloned.ImageProcessor = next.ImageProcessor
		if o.Has("fileStore") {
			cloned.FileStore, _ = next.FileStore.(platform.FileStore)
		}
		applyGatewayOverlay(&cloned, o)
		service = &cloned
	}
	retain(service.Upstreams(), o.Field("ref").(*Reference))
	return service
}

const stageServiceSource = stageSocketSource + `
const childBindings=new WeakMap();
class StageRef{constructor(value){this.value=value}}
function stageCapture(begin){
 return input=>{
  if(!(input.body instanceof ReadableStream))return begin(input);
  const it=iterateReadableStream(input.body);
  return begin({...input,body:{async read(){const v=await it.next();return v.done?null:v.value},close:()=>it.return()}})
 }
}
function gatewayServices(s,save){
 if(s.saveAuth){s.saveAuth(s.auth);delete s.saveAuth}
 const factory=s.http.fetcher;
 s.http.fetcher=upstream=>{
  const fetch=factory(upstream);
  return async(url,init)=>{
   if(!H.isReplayableBody(init?.body))return fetch(url,init);
   init.signal?.throwIfAborted();
   const size=replayableLength(init.body),headers=new Headers(init.headers);
   headers.set("content-length",size);
   return fetch(url,{...toRequestInit(init,await init.body.open()),headers,duplex:"half"})
  }
 };
 if(s.http.capture)s.http.capture=stageCapture(s.http.capture);
 if(s.dump?.httpCapture)s.dump.httpCapture=stageCapture(s.dump.httpCapture);
 if(s.gatewayRepo){const load=s.gatewayRepo;Object.defineProperty(s,"gatewayRepo",{enumerable:true,configurable:true,get(){return nativeRepo(load)}})}
 if(s.clientSignal)s.clientSignal=watchSignal(s.clientSignal);
 if(s.externalResourceFetcher)s.externalResourceFetcher=nativeExternal(s.externalResourceFetcher);
 if(s.fileStore)s.fileStore=nativeFiles(s.fileStore);
 if(s.attemptRetention){const get=s.attemptRetention.foregroundAborted;Object.defineProperty(s.attemptRetention,"foregroundAborted",{get})}
 if(s.responsesSession){const get=s.responsesSession.prefixHasher;let hasher;Object.defineProperty(s.responsesSession,"prefixHasher",{get:()=>hasher??=get()})}
 if(s.ws){
  const acquire=s.ws.acquire;s.ws.setState.retain=true;
  s.ws.acquire=async({signal,...input})=>{
   signal?.throwIfAborted();const {context,cancel}=go.deps.fetchContext();
   try{const w=await raceSignal(acquire(input,context),signal);return {...w,connection:socketConnection(w.connection)}}finally{cancel()}
  }
 }
 if(s.subRequestServices){
  const create=s.subRequestServices;
  s.subRequestServices=()=>{
   const sub=create();
   for(const key of ["auth","onAfterDrain","clientSignal","fileStore","imageProcessor","externalResourceFetcher","localWebSearch"])if(key in s)sub[key]=s[key];
   return sub
  }
 }
 if(s.localWebSearch){const search=s.localWebSearch,load=search.resolveBackend;let backend;
  search.resolveBackend=()=>backend??=load().catch(e=>{backend=undefined;throw e});
  search.createSession=opts=>({...opts,pageCache:new Map(),getBackend:search.resolveBackend,repo:s.gatewayRepo})
 }
 if(typeof save==="function")save(s);
 else{
  // Object spread creates a new container but shares the child's factories.
  const binding={handle:save,source:new WeakRef(s)};
  childBindings.set(s,binding);
  childBindings.set(s.http.fetcher,binding);
  if(s.subRequestServices)childBindings.set(s.subRequestServices,binding)
 }
 return s
}
`
