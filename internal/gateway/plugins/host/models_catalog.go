package host

import (
	"context"
	"net/http"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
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
 modelsCatalog:async(load,hooks,user,apiKey,url,init,watch)=>{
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
   const {rows,sources}=await load();
   const upstreams=new Map();
   for(const source of sources){
    const {id}=source.upstream;
    if(upstreams.has(id))source.upstream=upstreams.get(id);
    else upstreams.set(id,source.upstream)
   }
   let entries=freeze(rows.map(([model,refs])=>({model,contributions:refs.map(i=>sources[i])})));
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
   data=pack(entries,new Set(),false,true);
   return new Response(null)
  }},url,init,{},"",{},watch);
  return data??response
 },
`

// The bridge copies objects by value. Index shared contributions once so aliases
// and their targets reference the same objects in the plugin realm.
func catalogRows(entries *jsonx.Array) *jsonx.Object {
	rows, sources := jsonx.NewArray(), jsonx.NewArray()
	indices := make(map[*jsonx.Object]int)
	for _, value := range entries.All() {
		entry := value.(*jsonx.Object)
		contributions, _ := entry.Array("contributions")
		refs := jsonx.NewArray()
		for _, v := range contributions.All() {
			source := v.(*jsonx.Object)
			i, ok := indices[source]
			if !ok {
				i = sources.Len()
				indices[source] = i
				sources.Append(source)
			}
			refs.Append(i)
		}
		rows.Append(jsonx.NewArray(entry.Field("model"), refs))
	}
	return object("rows", rows, "sources", sources)
}

func RunModelsCatalog(r *http.Request, hooks []ModelsCatalogHook, load func() (*jsonx.Array, error)) (*jsonx.Array, http.Handler, error) {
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
		return catalogRows(entries), nil
	})
	v, err := runtime.run(ctx, "modelsCatalog", loadEntries, handlers, u, k, url.String(), object("method", r.Method, "headers", headers), callback(abort.watch))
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
