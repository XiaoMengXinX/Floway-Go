package host

import (
	"context"
	"net/http"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// CatalogOutput selects which transformed values cross the JS boundary.
type CatalogOutput string

const (
	CatalogJSON     CatalogOutput = "json"
	CatalogGemini   CatalogOutput = "gemini"
	CatalogAgent    CatalogOutput = "agent"
	CatalogTypeSafe CatalogOutput = "typesafe"
	CatalogClaude   CatalogOutput = "claude"
	CatalogCodex    CatalogOutput = "codex"
)

type ModelsCatalogHook struct {
	PluginID, ID string
	Order        float64
	Setup        *jsonx.Object
	Transform    *Function
	Formatter    *jsonx.Object
}

// Class instances arrive as references because their methods are inherited.
func ModelsFormatter(value any) (*jsonx.Object, error) {
	if ref, ok := value.(*Reference); ok {
		methods, err := ref.realm.run(context.Background(), "modelsFormatter", ref)
		if err != nil {
			return nil, err
		}
		o := methods.(*jsonx.Object)
		retain(o, ref)
		return o, nil
	}
	o, _ := value.(*jsonx.Object)
	return o, nil
}

// Keep entries in the realm between callbacks, including values with JS identity.
const modelsCatalogActions = `
 bindModels(c){
  const {kv,files,registerModelsTransform:transform,registerModelsFormatter:formatter}=c;
  const context=ctx=>Object.freeze({...ctx,kv,files});
  if(transform)c.registerModelsTransform=(id,fn)=>transform(id,typeof fn==="function"
   ? (entries,ctx)=>fn(entries,context(ctx)) : fn);
  if(formatter)c.registerModelsFormatter=(id,f)=>{
   if(!f||typeof f!=="object"||Array.isArray(f))return formatter(id,f);
   return formatter(id,{
    match:typeof f.match==="function"?ctx=>f.match(context(ctx)):undefined,
    format:typeof f.format==="function"?(entries,ctx)=>f.format(entries,context(ctx)):undefined
   })
  }
 },
 modelsFormatter:f=>pack({match:f.match,format:f.format}),
 catalogPricing:model=>{
  const price=model.pricing;
  return price?packRequestJSON(price,"pricing",new Set()):["u"]
 },
 modelsCatalog:async(load,hooks,user,apiKey,url,init,watch,output)=>{
  // Built-in clients read fields from the transformed objects. A model's
  // own toJSON belongs only to the default list.
  function pick(value,keys){
   const fields={};
   for(const key of keys)if(key in value)fields[key]=value[key];
   return fields
  }
  function tokenLimits(limits,keys){
   const fields={};
   for(const key of keys){
    const value=limits[key];
    if(value!==undefined)fields[key]=value
   }
   return fields
  }
  function codexSource({upstream,model}){
   const source=pick(model,["upstreamModelId","display_name","kind","endpoints","options","generation"]);
   if(upstream.kind==="chatgpt"){
    const data=model.upstreamData;
    if(data!=null)source.upstreamData=pick(Object(data),["supportsDisabledReasoning"])
   }
   return {upstream:pick(upstream,["id","kind","name","hue"]),model:source}
  }
  function projectCatalogEntry({model,contributions},output){
   const {id,display_name}=model;
   if(output==="typesafe"){
    const created_at=model.created_at;
    if(created_at!=null&&typeof created_at.slice!=="function")throw new TypeError("model.created_at?.slice is not a function");
    return pack({model:{id,display_name,created_at:created_at?.slice(0,10)}})
   }
   const {limits}=model;
   if(output==="claude"){
    const fields={id,display_name,created_at:model.created_at??undefined,
     limits:tokenLimits(limits,["max_context_window_tokens","max_output_tokens"])};
    return ["o",0,"model",packRequestJSON(fields,"model",new Set())]
   }
   if(output==="gemini"){
    const fields=pack({id,display_name,kind:model.kind,endpoints:model.endpoints,
     limits:tokenLimits(limits,["max_context_window_tokens","max_prompt_tokens","max_output_tokens"])},new Set(),false,true);
    // A filtered model or a different id must not trigger pricing getters.
    if("pricing" in model){
     const descriptor=Object.getOwnPropertyDescriptor(model,"pricing");
     const price=descriptor&&"value" in descriptor?packData(descriptor.value):undefined;
     fields.push("pricing",price??["catalogPricing",hold(model)])
    }
    return ["o",0,"model",fields]
   }
   const entry={model:pick(model,["id","display_name","kind","limits","endpoints","pricing","generation"])};
   if(output==="codex"){
    const alias=model.aliasedFrom;
    if(alias!==undefined)entry.model.aliasedFrom=alias;
    entry.contributions=contributions.map(codexSource)
   }
   return pack(entry,new Set(),false,true)
  }
  const record=v=>v!==null&&typeof v==="object"&&!Array.isArray(v);
  const string=v=>typeof v==="string";
  const model=m=>record(m)&&string(m.id)&&string(m.kind)&&record(m.limits)&&record(m.endpoints)&&
   record(m.opaqueBlobCompatibilityScope)&&typeof m.opaqueBlobCompatibilityScope.bindToUpstream==="boolean";
  const source=c=>record(c)&&record(c.upstream)&&string(c.upstream.id)&&string(c.upstream.kind)&&
   string(c.upstream.name)&&typeof c.upstream.hue==="number"&&model(c.model)&&string(c.model.upstreamModelId)&&record(c.model.options);
  const valid=e=>record(e)&&model(e.model)&&e.model.id!==""&&e.model.object==="model"&&e.model.type==="model"&&
   string(e.model.display_name)&&Array.isArray(e.contributions)&&validSources(e.contributions);
  function validSources(items){
   for(const item of items)if(!source(item))return false;
   return true
  }
  function freeze(entries){
   for(const e of entries){
    for(const c of e.contributions){
     Object.freeze(c.upstream);
     Object.freeze(c.model);
     Object.freeze(c)
    }
    Object.freeze(e.contributions);
    Object.freeze(e.model);
    Object.freeze(e)
   }
   return Object.freeze(entries)
  }
  Object.freeze(user);
  Object.freeze(apiKey.upstreamIds);
  Object.freeze(apiKey);
  let data;
  const response=await actions.request({async fetch(req){
   const context=h=>{
    const url=new URL(req.url);
    url.searchParams.delete("key");
    return Object.freeze({pluginId:h.pluginId,kv:undefined,files:undefined,user,apiKey,headers:new Headers(req.headers),url,signal:req.signal})
   };
   let selected;
   for(const hook of hooks){
    if(!hook.formatter)continue;
    const match=hook.formatter.match(context(hook));
    if(typeof match!=="boolean")throw new Error('Models catalog formatter "'+hook.id+'" match() must return a boolean');
    if(match){selected=hook;break}
   }
   if(!selected&&!hooks.some(h=>h.transform)){
    data=["u"];
    return new Response(null)
   }
   let entries=await load();
   const upstreams=new Map();
   for(const entry of entries)for(const source of entry.contributions){
    const {id}=source.upstream;
    if(upstreams.has(id))source.upstream=upstreams.get(id);
    else upstreams.set(id,source.upstream)
   }
   entries=freeze(entries);
   for(const hook of hooks){
    const transform=hook.transform;
    if(!transform)continue;
    entries=await transform(entries,context(hook));
    const prefix='Models catalog transform "'+hook.id+'"';
    if(!Array.isArray(entries))throw new Error(prefix+" must return an array of ModelsCatalogEntry");
    const next=Object.isFrozen(entries)?entries:[];
    for(let i=0;i<entries.length;i++){
     const entry=entries[i];
     if(!valid(entry))
      throw new Error(prefix+" returned an invalid ModelsCatalogEntry at index "+i);
     if(next!==entries)next.push(entry)
    }
    entries=freeze(next)
   }
   if(selected){
    const result=await selected.formatter.format(entries,context(selected));
    if(!(result instanceof Response))throw new Error('Models catalog formatter "'+selected.id+'" must return a Response');
    return result
   }
   // Read pagination ids before any model serializer can mutate shared state.
   data=["a"];
   if(output==="json"){
    const models=Array.from(entries,e=>e.model);
    const first=models[0]?.id,last=models.at(-1)?.id;
    for(let i=0;i<models.length;i++){
     const item=["o",0,"model",packRequestJSON(models[i],String(i),new Set())];
     if(i===0||i===models.length-1)item.push("id",i===0?first:last);
     data.push(item)
    }
   }else{
    for(const entry of entries)data.push(projectCatalogEntry(entry,output))
   }
   return new Response(null)
  }},url,init,{},{},watch);
  return data??response
 },
`

// A catalog is a graph of shallow copies. Keep the original shared subtrees
// within one load, including nested fields of otherwise distinct models.
type catalogGraph struct{ entries *jsonx.Array }

func (r *realm) encodeCatalog(graph catalogGraph) any {
	indices := make(map[any]int)
	var visit func(any) any
	visit = func(v any) any {
		switch v.(type) {
		case *jsonx.Object, *jsonx.Array:
			if id, ok := indices[v]; ok {
				return jsonx.NewArray("catalogRef", num(id))
			}
			id := len(indices)
			indices[v] = id
			return jsonx.NewArray("catalogNode", num(id), encodeContainer(v, visit))
		default:
			return r.encode(v)
		}
	}
	return jsonx.NewArray("catalog", visit(graph.entries))
}

func RunModelsCatalog(r *http.Request, hooks []ModelsCatalogHook, output CatalogOutput, load func() (*jsonx.Array, error)) (*jsonx.Array, http.Handler, error) {
	ctx := r.Context()
	user, err := gw.UserFromContext(ctx)
	if err != nil {
		return nil, nil, err
	}
	key, err := gw.APIKeyFromContext(ctx)
	if err != nil {
		return nil, nil, err
	}
	u := object("id", user.ID, "username", user.Username, "email", nil, "isAdmin", user.IsAdmin)
	set(u, "email", user.Email)
	k := object("id", key.ID, "name", key.Name, "upstreamIds", nil)
	if key.UpstreamIDs != nil {
		k.Set("upstreamIds", key.UpstreamIDs)
	}
	url := *r.URL
	if !url.IsAbs() {
		url.Host = r.Host
		url.Scheme = "http"
		if r.TLS != nil {
			url.Scheme = "https"
		}
	}
	headers := jsonx.NewArray()
	for name, values := range r.Header {
		if contracts.IsSensitiveHeader(name) {
			continue
		}
		for _, value := range values {
			headers.Append(jsonx.NewArray(name, value))
		}
	}
	if r.Host != "" && r.Header.Get("Host") == "" {
		headers.Append(jsonx.NewArray("host", r.Host))
	}
	handlers := jsonx.NewArray()
	var runtime *realm
	for _, h := range hooks {
		item := object("id", h.ID, "pluginId", h.PluginID)
		if h.Transform != nil {
			runtime = h.Transform.realm
			item.Set("transform", h.Transform)
		} else {
			runtime = h.Formatter.Field("match").(*Function).realm
			item.Set("formatter", h.Formatter)
		}
		handlers.Append(item)
	}
	var abort routeAbort
	loadEntries := asyncCallback(func(context.Context, []any) (any, error) {
		entries, err := load()
		if err != nil {
			return nil, err
		}
		return catalogGraph{entries}, nil
	})
	v, err := runtime.run(ctx, "modelsCatalog", loadEntries, handlers, u, k, url.String(), object("method", r.Method, "headers", headers), callback(abort.watch), string(output))
	if data, ok := v.(*jsonx.Array); (ok || v == jsonx.Undefined) && err == nil {
		abort.finish(ctx)
		return data, nil, nil
	}
	status, header, body, err := routeResponse(ctx, &abort, v, err)
	if err != nil {
		return nil, nil, err
	}
	return nil, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for name, values := range header {
			for _, value := range values {
				w.Header().Add(name, value)
			}
		}
		w.WriteHeader(status)
		gw.WriteResponseStream(w, body)
	}), nil
}
