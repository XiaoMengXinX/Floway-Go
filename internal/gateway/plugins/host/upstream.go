package host

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func builtinRuntime(_ context.Context, a []any) (any, error) {
	key := str(a[0])
	reg, err := core.Registry.Get(key)
	if err != nil {
		return nil, err
	}
	pipelines := jsonx.NewObject()
	if reg.Kind == "custom" {
		if p := reg.Pipelines[core.AlphaSearch]; p != nil {
			pipelines.Set(string(core.AlphaSearch), p)
		}
	}
	if reg.Kind == "custom" || reg.Kind == "azure" {
		if p := reg.Pipelines[core.OpenAICompletions]; p != nil {
			pipelines.Set(string(core.OpenAICompletions), p)
		}
	}
	for _, op := range core.ProtocolOps {
		if p := reg.Pipelines[op]; p != nil {
			pipelines.Set(string(op), p)
		}
	}
	return object("kind", reg.Kind, "defaultOptions", reg.DefaultOptions, "catalogMode", string(reg.CatalogMode), "pipelines", pipelines), nil
}
func runtimeEntries(values *jsonx.Array) ([]*core.Registration, error) {
	list := make([]*core.Registration, 0, values.Len())
	for _, value := range values.All() {
		rt := asObject(value)
		reg, err := Registration(object("kind", rt.Field("kind"), "runtime", rt))
		if err != nil {
			return nil, err
		}
		list = append(list, reg.Runtime)
	}
	return list, nil
}
func runtimeRegistry() *jsonx.Object {
	return object("get", callback(builtinRuntime),
		"register", callback(func(_ context.Context, a []any) (any, error) {
			regs, e := runtimeEntries(jsonx.NewArray(a[0]))
			if e != nil {
				return nil, e
			}
			return jsonx.Undefined, core.Registry.RegisterBuiltin(regs[0])
		}),
		"replaceAllForTesting", callback(func(_ context.Context, a []any) (any, error) {
			regs, e := runtimeEntries(asArray(a[0]))
			if e != nil {
				return nil, e
			}
			_, e = core.Registry.ReplaceAllBuiltinsForTesting(regs)
			return jsonx.Undefined, e
		}),
		"setPluginOverlay", callback(func(_ context.Context, a []any) (any, error) {
			regs, e := runtimeEntries(asArray(a[1]))
			if e != nil {
				return nil, e
			}
			return core.Registry.SetPluginOverlay(str(a[0]), regs)
		}),
		"has", callback(func(_ context.Context, a []any) (any, error) { return core.Registry.Has(str(a[0])), nil }),
		"kinds", callback(func(context.Context, []any) (any, error) { return core.Registry.Kinds(), nil }),
		"isBuiltin", callback(func(_ context.Context, a []any) (any, error) { return core.Registry.IsBuiltin(str(a[0])), nil }),
		"getVersion", callback(func(context.Context, []any) (any, error) { return core.Registry.Version(), nil }),
		"getPluginOwner", callback(func(_ context.Context, a []any) (any, error) {
			s, ok := core.Registry.PluginOwner(str(a[0]))
			if !ok {
				return nil, nil
			}
			return s, nil
		}),
		"clearPluginOverlay", callback(func(_ context.Context, a []any) (any, error) { return core.Registry.ClearPluginOverlay(str(a[0])) }))
}
func upstreamBindings() *jsonx.Object {
	return object("registry", runtimeRegistry(), "direct", shared.DirectFallbackIDs, "ids", shared.UpstreamOptionIDs,
		"kind", callback(func(_ context.Context, a []any) (any, error) {
			return string(shared.KindForEndpoints(asObject(a[0]))), nil
		}),
		"modelID", callback(func(_ context.Context, a []any) (any, error) { return shared.PublicModelID(asObject(a[0])), nil }),
		"effective", callback(func(_ context.Context, a []any) (any, error) {
			return shared.ResolveEffectiveOptions(asObject(a[0]), modelList(a[1])...), nil
		}),
		"assertKind", callback(func(_ context.Context, a []any) (any, error) {
			return jsonx.Undefined, shared.AssertUpstreamKind(str(a[0]))
		}),
		"path", callback(func(_ context.Context, a []any) (any, error) {
			p, err := shared.ValidateUpstreamPath(a[0], str(a[1]))
			if err != nil {
				return object("ok", false, "error", err.Error()), nil
			}
			return object("ok", true, "value", p), nil
		}),
		"ws", callback(func(_ context.Context, a []any) (any, error) { return core.ToWebSocketURL(str(a[0])) }),
		"join", callback(func(_ context.Context, a []any) (any, error) {
			return shared.JoinBaseAndPath(str(a[0]), str(a[1])), nil
		}),
		"hue", callback(func(_ context.Context, a []any) (any, error) { return shared.NormalizeUpstreamHue(a[0]) }),
		"models", callback(func(_ context.Context, a []any) (any, error) { return shared.ModelsField(a[0], str(a[1])) }),
		"options", callback(func(_ context.Context, a []any) (any, error) { return shared.NormalizeOptionOverrides(a[0]) }),
		"wire", callback(func(_ context.Context, a []any) (any, error) { return shared.ParseOptionOverridesWire(a[0]) }),
		"target", callback(func(_ context.Context, a []any) (any, error) {
			var path, protocol string
			if a[0] == "decision" {
				t, e := shared.RequireDecisionTarget(asObject(a[1]))
				if e != nil {
					return nil, e
				}
				path, protocol = t.Path, string(t.Protocol)
			} else {
				t, e := shared.RequireRerankTarget(asObject(a[1]))
				if e != nil {
					return nil, e
				}
				path, protocol = t.Path, string(t.Protocol)
			}
			target := object("protocol", protocol)
			if path != "" {
				target.Set("path", path)
			}
			return target, nil
		}),
		"stateless", callback(func(_ context.Context, a []any) (any, error) {
			r, err := readRecord(asObject(a[0]))
			if err != nil {
				return nil, err
			}
			return cp.StatelessUpstream(r)
		}),
		"resolveFetcher", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			o := asObject(a[0])
			opts := cp.FetcherOptions{}
			if id, ok := o.String("upstreamId"); ok {
				opts.UpstreamID = &id
			}
			if loc, ok := o.String("runtimeLocation"); ok {
				opts.RuntimeLocation = &loc
			}
			if list, ok := o.Array("override"); ok {
				u, err := readRecord(object("proxyFallbackList", list))
				if err != nil {
					return nil, err
				}
				opts.Override = append([]shared.ProxyFallbackEntry{}, u.ProxyFallbackList...)
			}
			f, err := cp.ResolveFetcher(ctx, opts)
			if err != nil {
				return nil, err
			}
			return fetcher(f), nil
		}))
}

const upstreamSource = `
const up=go.up;
const cache=new Map();
let version;
const upstreamRegistry={...up.registry,get(k){
 const n=this.getVersion();if(n!==version){cache.clear();version=n}
 if(!cache.has(k))cache.set(k,up.registry.get(k));
 return cache.get(k)
},find(k){if(this.has(k))return this.get(k)},list(){return this.kinds().map(k=>this.get(k))}};
class UpstreamGoneError extends Error{
 constructor(id){super("Upstream "+id+" disappeared before its state could be written");this.upstreamId=id;this.name="UpstreamGoneError"}
}
class UpstreamContractError extends Error{
 constructor(message,options){super(message,options);this.name="UpstreamContractError";this.status=options.status;this.contentType=options.contentType;this.bodySnippet=options.bodySnippet;this.headers=options.headers}
}
class UpstreamModelsUnavailableError extends Error{
 constructor(httpResponse,cause,displayResponse){super("Upstream model listing failed",{cause});this.httpResponse=httpResponse;
 if(displayResponse==null&&httpResponse){let body=httpResponse.body;try{body=JSON.stringify(JSON.parse(body),null,2)}catch{}displayResponse={status:httpResponse.status,headers:[...new Headers(httpResponse.headers)],body:body.length>12288?body.slice(0,12288)+"…":body}}
 this.displayResponse=displayResponse??null;
 this.name="UpstreamModelsUnavailableError"}
}
class OAuthTokenRateLimitError extends Error{
 constructor(options){super(options.message,options);this.name="OAuthTokenRateLimitError";this.status=options.status;this.body=options.body;this.retryAfter=options.retryAfter;this.headers=options.headers}
}
function createSnapshotConfigReader(kind,parse){
 const parsed=new WeakMap();return snapshot=>{
  if(snapshot.kind!==kind)throw new TypeError("Expected "+kind+" upstream record, got "+snapshot.kind);
  if(!parsed.has(snapshot)){const value=parse(snapshot.config);if(value!==undefined)parsed.set(snapshot,value);return value}
  return parsed.get(snapshot)
 }
}
function raceSignal(task,signal){
 if(!signal)return task;
 if(signal.aborted)return Promise.reject(signal.reason);
 return new Promise((resolve,reject)=>{
  const abort=()=>reject(signal.reason);
  signal.addEventListener("abort",abort,{once:true});
  task.then(resolve,reject).finally(()=>signal.removeEventListener("abort",abort))
 })
}
function createOAuthFlightRegistry({timeoutMs=15000}={}){
 const flights=new Map();
 async function runSingleFlight({key,signal,detach,timeoutMs:ms=timeoutMs,execute}){
  if(flights.has(key))return raceSignal(flights.get(key),signal);
  signal?.throwIfAborted();
  const c=new AbortController(),effective=detach||!signal?c.signal:AbortSignal.any([signal,c.signal]);
  const pending=Promise.withResolvers();
  if(detach){
   flights.set(key,pending.promise);
   try{detach(async()=>{try{await pending.promise}catch{}})}catch(e){flights.delete(key);throw e}
  }
  const timer=setTimeout(()=>{
   const e=new Error("OAuth token refresh timed out after "+ms+"ms");e.name="OAuthRefreshTimeoutError";e.timeoutMs=ms;e[H.HTTP_TRANSPORT_FAILURE]=true;
   c.abort(e)
  },ms);
  const settle=(ok,value)=>{clearTimeout(timer);if(detach)flights.delete(key);(ok?pending.resolve:pending.reject)(value)};
  try{raceSignal(Promise.resolve(execute(effective)),effective).then(v=>settle(true,v),e=>settle(false,e))}
  catch(e){settle(false,e)}
  return raceSignal(pending.promise,signal)
 }
 return {runSingleFlight,inFlightSize:()=>flights.size}
}
const defaultFlight=createOAuthFlightRegistry();
async function resolveOAuthAccessToken(o){
 const {key,force=false,registry=defaultFlight,detach,timeoutMs,signal}=o;
 return registry.runSingleFlight({key:JSON.stringify([key,force]),detach,timeoutMs,signal,execute:async signal=>{
  async function resolve(force,recoverable){
   const state=await o.loadAccount();
   if(!force&&state.accessToken!=null&&state.accessTokenUsable)return {entry:state.accessToken,freshlyMinted:false};
   if(state.refreshToken==null)return o.onUnrefreshable(state,force);
   let minted;
   try{minted=await o.mint(state.refreshToken,state,signal)}catch(e){
    if(recoverable&&o.isRefreshRaceError?.(e)){
     let next;
     if(o.loadForRecovery)next=await o.loadForRecovery();
     else try{next=await o.loadAccount()}catch{}
     if(next?.active&&next.refreshToken!=null&&next.refreshToken!==state.refreshToken){
      o.onRefreshRaceRecovered?.(next);
      if(next.accessToken!=null&&next.accessTokenUsable)return {entry:next.accessToken,freshlyMinted:false};
      return resolve(false,false)
     }
    }
    await o.onRefreshError?.(e,state);throw e
   }
   return {entry:await o.persist(minted,state),freshlyMinted:true}
  }
  return resolve(force,true)
 }})
}
async function fetchUpstreamModels(fetch,read){
 let res,value;
 try{res=await fetch()}catch(e){throw new UpstreamModelsUnavailableError(null,e)}
 if(!res.ok)throw new UpstreamModelsUnavailableError({status:res.status,headers:[...res.headers],body:await res.text()});
 try{value=await res.json()}catch(e){throw new UpstreamModelsUnavailableError(null,e)}
 const list=read(value);
 if(list===null)throw new UpstreamModelsUnavailableError(null,new Error("Invalid /models response shape"));
 return list
}
function joinBaseAndPath(base,path){return up.join(base,path)}
const sharedExports={UpstreamGoneError,createSnapshotConfigReader,joinBaseAndPath,DIRECT_FALLBACK_IDS:up.direct,
 UPSTREAM_HUE_DEGREES:360,publicModelId:up.modelID,resolveEffectiveOptions:up.effective,
 assertUpstreamKind:up.assertKind,isRecord:v=>cp.isRecord(v),isDirectFallbackId:id=>up.direct.includes(id),normalizeUpstreamHue:up.hue,
 normalizeOptionOverrides:up.options,parseOptionOverridesWire:up.wire,modelsField:up.models,validateUpstreamPath:up.path,
 requireDecisionTarget:m=>up.target("decision",m),requireRerankTarget:m=>up.target("rerank",m)
};
const UPSTREAM_KIND_PATTERN=/^[a-z0-9][a-z0-9-]*$/;
Object.assign(US,sharedExports,{UPSTREAM_OPTION_IDS:up.ids,UPSTREAM_KIND_PATTERN,isValidUpstreamKind:k=>UPSTREAM_KIND_PATTERN.test(k),
 kindForEndpoints:up.kind,DIRECT_FETCH_ID:up.direct[0],DIRECT_CONNECT_ID:up.direct[1]});
Object.assign(U,sharedExports,{upstreamRegistry,UpstreamContractError,UpstreamModelsUnavailableError,OAuthTokenRateLimitError,
 createOAuthFlightRegistry,resolveOAuthAccessToken,fetchUpstreamModels,toWebSocketUrl:up.ws,MAX_OPAQUE_TRAILER_BYTES:65535,
 isOAuthTokenRateLimitError:e=>e instanceof OAuthTokenRateLimitError,concatBytes:(...a)=>concat(a),uint16be:n=>Uint8Array.of(n>>8,n),
 upstreamRequiresNetworkForModels:r=>{const rt=upstreamRegistry.get(r.kind);return rt.requiresNetworkForModels?.(r)??rt.catalogMode!=="local-manual"},
 recordUpstreamMetrics:async(repo,id,samples,t)=>{for(const s of samples)await repo.recordUpstreamMetric(id,s.name,s.labels,s.value,t)},
 runScheduledUsageRefresh:async(r,opts,location,refresh)=>{await refresh(await opts.fetcher(r),opts.repo)}
});
Object.assign(cp,{statelessUpstream:up.stateless,resolveControlPlaneFetcher:up.resolveFetcher});
`
