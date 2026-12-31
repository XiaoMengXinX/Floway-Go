package host

import (
	"context"
	"runtime"
	"sync"
	"weak"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

// Reuse the JS receiver in its own realm. Calling its synchronous hooks
// through the Go registration would try to enter the same VM turn twice.
type runtimeReceiver struct {
	realm *realm
	value *jsonx.Object
}

var runtimeReceivers sync.Map // weak.Pointer[core.Registration] -> runtimeReceiver

func retainRuntime(reg *core.Registration, rt *jsonx.Object) {
	ref := retainedRef(rt)
	if ref == nil {
		// Go callers can also supply a plain object containing JS functions.
		for _, v := range rt.All() {
			if f, ok := v.(*Function); ok {
				ref = f.Reference
				break
			}
		}
	}
	if ref != nil {
		key := weak.Make(reg)
		runtimeReceivers.Store(key, runtimeReceiver{ref.realm, rt})
		runtime.AddCleanup(reg, func(key weak.Pointer[core.Registration]) { runtimeReceivers.Delete(key) }, key)
	}
}

func builtinRuntime(ctx context.Context, a []any) (any, error) {
	key := str(a[0])
	reg, err := core.Registry.Get(key)
	if err != nil {
		return nil, err
	}
	receiver, plugin := runtimeReceivers.Load(weak.Make(reg))
	if plugin && receiver.(runtimeReceiver).realm == ctx.(*callbackContext).realm {
		return object("receiver", receiver.(runtimeReceiver).value), nil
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
	rt := object("kind", reg.Kind, "defaultOptions", reg.DefaultOptions, "catalogMode", string(reg.CatalogMode), "pipelines", pipelines)
	if reg.OptionDefaultsForRecord != nil {
		rt.Set("optionDefaultsForRecord", recordHook(func(_ context.Context, u *shared.UpstreamRecord, _ any) (any, error) {
			options, err := core.CallHook(reg.OptionDefaultsForRecord, u)
			if options == reg.DefaultOptions && err == nil {
				return jsonx.Undefined, nil
			}
			return options, err
		}))
	}
	if reg.RequiresNetworkForModels != nil {
		rt.Set("requiresNetworkForModels", recordHook(func(_ context.Context, u *shared.UpstreamRecord, _ any) (any, error) {
			return reg.ModelsNeedNetwork(u)
		}))
	}
	if reg.ModelRefreshPluginRequirements != nil {
		rt.Set("modelRefreshPluginRequirements", recordHook(func(_ context.Context, u *shared.UpstreamRecord, _ any) (any, error) {
			requirements, err := reg.ModelRefreshPluginRequirements(u)
			if err != nil || requirements == nil {
				return jsonx.Undefined, err
			}
			out := jsonx.NewObject()
			for key, ids := range requirements {
				out.Set(key, ids)
			}
			return out, nil
		}))
	}
	if reg.SameRemoteConnection != nil {
		rt.Set("sameRemoteConnection", recordHook(func(_ context.Context, previous *shared.UpstreamRecord, next any) (any, error) {
			current, err := readRecord(asObject(next))
			if err != nil {
				return nil, err
			}
			return reg.SameRemoteConnection(previous, current)
		}))
	}
	if reg.ProjectManualModels != nil {
		rt.Set("projectManualModels", recordHook(func(_ context.Context, u *shared.UpstreamRecord, manual any) (any, error) {
			return reg.ProjectManualModels(u, modelList(manual))
		}))
	}
	// Vertex projects the manual catalog before constructing the promise.
	syncModels := !plugin && reg.Kind == "vertex"
	if reg.GetModels != nil {
		getModels := recordHook(func(ctx context.Context, u *shared.UpstreamRecord, input any) (any, error) {
			o := asObject(input)
			models, err := reg.GetModels(ctx, u, core.ModelsRequest{
				Fetcher: registryFetcher(o.Field("fetcher")), Repo: registryRepo(o), ManualModels: modelList(o.Field("manualModels")),
			})
			if e, ok := err.(*core.ModelsUnavailableError); ok {
				return object("httpResponse", registryResponse(e.HTTPResponse), "displayResponse", registryResponse(e.DisplayResponse), "cause", e.Cause), nil
			}
			return models, err
		})
		if syncModels {
			rt.Set("getModels", getModels)
		} else {
			rt.Set("getModels", asyncCallback(getModels))
		}
	}
	if reg.RunScheduledTask != nil {
		rt.Set("runScheduledTask", asyncCallback(recordHook(func(ctx context.Context, u *shared.UpstreamRecord, input any) (any, error) {
			o := asObject(input)
			task := core.ScheduledTask{Repo: registryRepo(o), Fetcher: func(ctx context.Context, r *shared.UpstreamRecord) (httpx.Fetcher, error) {
				f, err := method(ctx, o, "fetcher", record(r))
				return registryFetcher(f), err
			}}
			return jsonx.Undefined, reg.RunScheduledTask(ctx, u, task)
		})))
	}
	return object("runtime", rt, "syncModels", syncModels), nil
}

func recordHook(hook func(context.Context, *shared.UpstreamRecord, any) (any, error)) callback {
	return func(ctx context.Context, args []any) (any, error) {
		u, err := readRecord(asObject(args[0]))
		if err != nil {
			return nil, err
		}
		var input any
		if len(args) > 1 {
			input = args[1]
		}
		return hook(ctx, u, input)
	}
}

func registryResponse(res *core.ModelsResponse) *jsonx.Object {
	if res == nil {
		return nil
	}
	return object("status", res.Status, "headers", headerArray(res.Headers), "body", res.Body)
}

func registryFetcher(fn any) httpx.Fetcher { return bridgeFetcher(fn, false) }
func bridgeFetcher(fn any, withSignal bool) httpx.Fetcher {
	return func(ctx context.Context, url string, init httpx.FetchInit) (*httpx.Response, error) {
		opts := object("method", init.Method, "headers", linesArray(init.Headers))
		if withSignal {
			opts.Set("signal", signalBinding(ctx))
		}
		if init.Body != nil {
			body, err := httpx.ReadReplayableBody(ctx, init.Body)
			if err != nil {
				return nil, err
			}
			opts.Set("body", body)
		}
		switch init.Redirect {
		case httpx.RedirectManual:
			opts.Set("redirect", "manual")
		case httpx.RedirectError:
			opts.Set("redirect", "error")
		}
		v, err := Call(ctx, fn, jsonx.Undefined, url, opts)
		if err != nil {
			return nil, err
		}
		o := asObject(v)
		res := &httpx.Response{
			Status: integer(o.Field("status")), StatusText: str(o.Field("statusText")), Headers: httpx.NewHeaders(headerLines(o)),
			URL: str(o.Field("url")), Redirected: o.Field("redirected") == true,
		}
		if read, ok := o.Field("read").(*Function); ok {
			res.Body = &repoFileReader{fileUpload{ctx: ctx, pull: read}, o.Field("close").(*Function)}
		}
		return res, nil
	}
}

type registryStore struct{ repo *jsonx.Object }

func registryRepo(opts *jsonx.Object) *core.RuntimeRepo {
	store := registryStore{obj(opts, "repo")}
	return &core.RuntimeRepo{Upstreams: store, Metrics: store}
}

func (s registryStore) GetByID(ctx context.Context, id string) (*core.VersionedUpstream, error) {
	v, err := method(ctx, s.repo, "getById", id)
	if err != nil || v == nil {
		return nil, err
	}
	o := asObject(v)
	u, err := readRecord(o)
	if err != nil {
		return nil, err
	}
	version, _ := jsonx.ReadSafeInteger(o.Field("version"))
	return &core.VersionedUpstream{UpstreamRecord: *u, Version: version}, nil
}

func (s registryStore) SaveState(ctx context.Context, id string, mutate func(any, int64) (any, error)) error {
	_, err := method(ctx, s.repo, "saveState", id, callback(func(_ context.Context, a []any) (any, error) {
		version, _ := jsonx.ReadSafeInteger(a[1])
		return mutate(a[0], version)
	}))
	return err
}

func (s registryStore) Record(ctx context.Context, id string, sample shared.MetricSample) error {
	_, err := method(ctx, s.repo, "recordUpstreamMetric", id, sample.Name, sample.Labels, sample.Value, sample.Timestamp)
	return err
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
	return object("registry", runtimeRegistry(), "thresholds", shared.DefaultBudgetToEffortThresholds(), "direct", shared.DirectFallbackIDs, "ids", shared.UpstreamOptionIDs,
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

const upstreamSource = upstreamContributionSource + `
const up=go.up;
for(const key of ["register","replaceAllForTesting","setPluginOverlay"])up.registry[key].retain=true;
function registryFetcher(fetcher){
 return async(url,init)=>{
  const signal=init.signal&&watchSignal(init.signal);
  const res=await fetcher(url,signal?{...init,signal}:init);
  if(signal?.aborted){await res.body?.cancel(signal.reason);throw signal.reason}
  const head={status:res.status,statusText:res.statusText,url:res.url,redirected:res.redirected,headers:[...res.headers]};
  if(!res.body)return head;
  const it=iterateReadableStream(res.body);
  return {...head,async read(){const {done,value}=await it.next();return done?null:value},close:()=>it.return()}
 }
}
function registryRepo(repo){
 return {
  getById:id=>repo.upstreams.getById(id),
  saveState:(id,mutate)=>{mutate.retain=true;return repo.upstreams.saveState(id,mutate)},
  recordUpstreamMetric:(...args)=>repo.recordUpstreamMetric(...args)
 }
}
function registryEntry(k){
 const {receiver,runtime:rt,syncModels}=up.registry.get(k);
 if(receiver)return receiver;
 const {getModels,runScheduledTask,optionDefaultsForRecord,defaultOptions}=rt;
 if(optionDefaultsForRecord)rt.optionDefaultsForRecord=record=>{
  const options=optionDefaultsForRecord(record);
  return options===undefined?defaultOptions:options
 };
 if(syncModels&&getModels)rt.getModels=(record,{manualModels=[]})=>Promise.resolve(getModels(record,{manualModels}));
 else if(getModels)rt.getModels=async(record,{fetcher,repo,manualModels})=>{
  const result=await getModels(record,{fetcher:registryFetcher(fetcher),repo:registryRepo(repo),manualModels});
  if(Array.isArray(result))return result;
  throw new UpstreamModelsUnavailableError(result.httpResponse,result.cause??undefined,result.displayResponse)
 };
 if(runScheduledTask)rt.runScheduledTask=async(record,opts)=>runScheduledTask(record,{
  repo:registryRepo(opts.repo),fetcher:async r=>registryFetcher(await opts.fetcher(r))
 });
 return rt
}
const cache=new Map();
let version;
const upstreamRegistry={...up.registry,get(k){
 const n=this.getVersion();if(n!==version){cache.clear();version=n}
 if(!cache.has(k))cache.set(k,registryEntry(k));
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
const sharedExports={DEFAULT_BUDGET_TO_EFFORT_THRESHOLDS:up.thresholds,UpstreamGoneError,createSnapshotConfigReader,joinBaseAndPath,DIRECT_FALLBACK_IDS:up.direct,
 UPSTREAM_HUE_DEGREES:360,publicModelId:up.modelID,resolveEffectiveOptions:up.effective,
 assertUpstreamKind:up.assertKind,isRecord:v=>cp.isRecord(v),isDirectFallbackId:id=>up.direct.includes(id),normalizeUpstreamHue:up.hue,
 normalizeOptionOverrides:up.options,parseOptionOverridesWire:up.wire,modelsField:up.models,validateUpstreamPath:up.path,
 requireDecisionTarget:m=>up.target("decision",m),requireRerankTarget:m=>up.target("rerank",m)
};
const UPSTREAM_KIND_PATTERN=contracts.PLUGIN_CONTRIBUTION_ID_PATTERN;
Object.assign(US,sharedExports,{isNamespacedUpstreamKind:k=>contracts.isNamespacedContributionId(k),modelSupportsDecision:m=>m.endpoints.decision!==undefined,UPSTREAM_OPTION_IDS:up.ids,UPSTREAM_KIND_PATTERN,isValidUpstreamKind:k=>UPSTREAM_KIND_PATTERN.test(k),
 kindForEndpoints:up.kind,DIRECT_FETCH_ID:up.direct[0],DIRECT_CONNECT_ID:up.direct[1]});
Object.assign(U,sharedExports,{getUpstreamContributionRegistry,UpstreamPluginDependencyUnavailableError,upstreamRegistry,UpstreamContractError,UpstreamModelsUnavailableError,OAuthTokenRateLimitError,
 createOAuthFlightRegistry,resolveOAuthAccessToken,fetchUpstreamModels,toWebSocketUrl:up.ws,MAX_OPAQUE_TRAILER_BYTES:65535,
 isOAuthTokenRateLimitError:e=>e instanceof OAuthTokenRateLimitError,concatBytes:(...a)=>concat(a),uint16be:n=>Uint8Array.of(n>>8,n),
 upstreamRequiresNetworkForModels:r=>{const rt=upstreamRegistry.get(r.kind);return rt.requiresNetworkForModels?rt.requiresNetworkForModels(r):rt.catalogMode!=="local-manual"},
 recordUpstreamMetrics:async(repo,id,samples,t)=>{for(const s of samples)await repo.recordUpstreamMetric(id,s.name,s.labels,s.value,t)},
 runScheduledUsageRefresh:async(r,opts,lastObservedAt,refresh)=>{
  if(!r.enabled)return;
  const minutes=r.usageRefreshIntervalMinutes;
  if(!minutes||lastObservedAt!=null&&Date.now()-lastObservedAt<minutes*60000)return;
  await refresh(await opts.fetcher(r),opts.repo)
 }
});
Object.assign(cp,{statelessUpstream:up.stateless,resolveControlPlaneFetcher:up.resolveFetcher});
`
