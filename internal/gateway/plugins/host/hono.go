package host

const honoSource = `
function honoFormType(type){
 const mime=type?.split(";",1)[0].trim().toLowerCase();
 return mime==="multipart/form-data"||mime==="application/x-www-form-urlencoded"
}
function honoBody(req){
 // Share the pending read as well as its result. Raw stream access remains one-shot.
 let bytes,text,blob,form;
 const cached={headers:req.headers,bytes:()=>bytes??=req.bytes(),text:()=>text??=bodyMethods.text.call(cached)};
 const formData=()=>form??=bodyMethods.formData.call(cached);
 return {
  text:cached.text,json:()=>bodyMethods.json.call(cached),bytes:cached.bytes,arrayBuffer:()=>bodyMethods.arrayBuffer.call(cached),
  blob:()=>blob??=bodyMethods.blob.call(cached),formData,
  async parseBody({all,dot}={}){
   const fields=Object.create(null);
   if(!honoFormType(req.headers.get("content-type")))return fields;
   for(const [key,value] of await formData()){
    if(Array.isArray(fields[key]))fields[key].push(value);
    else if(all&&Object.hasOwn(fields,key))fields[key]=[fields[key],value];
    else fields[key]=key.endsWith("[]")?[value]:value
   }
   if(dot)for(const key of Object.keys(fields))if(key.includes(".")){
    const path=key.split("."),last=path.pop();
    let parent=fields;
    for(const part of path){
     if(Object.getPrototypeOf(parent[part]??{})!==null)parent[part]=Object.create(null);
     parent=parent[part]
    }
    parent[last]=fields[key];delete fields[key]
   }
   return fields
  }
 }
}
class Context{
 constructor(req,env,path=new URL(req.url).pathname,params={}){
  const u=new URL(req.url),query=u.searchParams,validated={};
  this.env=env;this.var={};this.vars=validated;this.headers=new Headers();
  this.req={raw:req,path:u.pathname,url:req.url,method:req.method,param:k=>k===undefined?params:params[k],
   header:k=>k===undefined?Object.fromEntries(req.headers):req.headers.get(k)??undefined,
   query:k=>k===undefined?Object.fromEntries([...query].reverse()):query.get(k)??undefined,
   queries:k=>k===undefined?Object.fromEntries([...new Set(query.keys())].map(key=>[key,query.getAll(key)])):query.has(k)?query.getAll(k):undefined,valid:k=>validated[k],
   ...honoBody(req)};
 }
 set(k,v){this.var[k]=v}
 get(k){return this.var[k]}
 header(k,v,o){const h=this.res?.headers??this.headers;if(v===undefined)h.delete(k);else if(o?.append)h.append(k,v);else h.set(k,v)}
 status(n){this.code=n}
 body(b,s,h){const headers=new Headers(this.headers);for(const [k,v] of new Headers(h))headers.set(k,v);return new Response(b,{status:s??this.code,headers})}
 json(v,s,h){return this.body(JSON.stringify(v),s,{"content-type":"application/json",...h})}
 text(v,s,h){
  if(s===undefined&&h===undefined&&this.code===undefined&&!this.res&&!this.headers.keys().next().value)return new Response(v);
  return this.body(v,s,{"content-type":"text/plain; charset=UTF-8",...h})
 }
 html(v,s,h){return this.body(v,s,{"content-type":"text/html; charset=UTF-8",...h})}
 redirect(location,s=302){return this.body(null,s,{location})}
}
function decodePath(path){
 try{return decodeURI(path)}catch{
  return path.replace(/(?:%[0-9a-fA-F]{2})+/g,run=>{try{return decodeURI(run)}catch{return run}})
 }
}
function match(path){
 const optional=/\/:([^/]+)\?$/.exec(path);
 if(optional){
  const omitted=match(path.slice(0,optional.index)||"/"),present=match(path.replace(/(\/:([^/]+?))\?(?=\/|$)/g,"$1"));
  return s=>omitted(s)??present(s)
 }
 const keys=[];
 const wildcard=path.endsWith("/*");
 const pattern=(wildcard?path.slice(0,-2):path).split("/").map(p=>{
  if(p==="*")return ".*";
  const param=/^:([^{}]+)(?:\{(.+)\})?$/.exec(p);
  if(!param)return RegExp.escape(p);
  keys.push(param[1]);return "("+(param[2]??"[^/]+")+")"
 }).join("/");
 const re=new RegExp("^"+pattern+(wildcard?"(?:/.*)?":"")+"$");
 return s=>{const m=re.exec(s);if(!m)return;return Object.fromEntries(keys.map((k,i)=>[k,decodeURIComponent(m[i+1])]).reverse())}
}
function joinPath(base,path){
 if(!base||base==="/")return path;
 return base.replace(/\/$/,"")+(path==="/"?"":"/"+path.replace(/^\//,""))
}
class Hono{
 base="";
 basePath(path){return Object.assign(new Hono(),this,{base:joinPath(this.base,path)})}
 routes=[];
 nf=c=>c.text("404 Not Found",404);
 onError(f){this.error=f;return this}
 notFound(f){this.nf=f;return this}
 on(method,path,...handlers){
  for(const m of [method].flat())for(const route of [path].flat()){
   const p=joinPath(this.base,route);
   for(const f of handlers)this.routes.push({method:m,path:p,match:match(p),handler:f})
  }
  return this
 }
 use(...args){if(typeof args[0]!=="string")args.unshift("*");return this.on("ALL",...args)}
 route(path,app){for(const r of app.routes)this.on(r.method,joinPath(path,r.path),r.handler);return this}
 matching(method,path){
  const found=[];
  for(const r of this.routes)if(r.method==="ALL"||r.method===(method==="HEAD"?"GET":method)){
   const params=r.match(path);if(params)found.push({...r,params})
  }
  return found
 }
 async fetch(req,env={},executionCtx,prefix="",variables){
  const path=decodePath(new URL(req.url).pathname);
  let routes=this.matching(req.method,path.startsWith(prefix)?path.slice(prefix.length)||"/":path);
  if(prefix&&path===prefix+"/")routes=routes.filter(r=>r.path!=="/");
  const params=Object.assign({},...routes.map(r=>r.params));
  const c=new Context(req,env,path,params);Object.assign(c.var,variables);c.executionCtx=executionCtx;c.notFound=()=>prefix?c.text("404 Not Found",404):this.nf(c);
  let last=-1;
  const next=async i=>{
   if(i<=last)throw new Error("next() called multiple times");last=i;
   try{
    const out=await (routes[i]?routes[i].handler(c,()=>next(i+1)):c.notFound());
    if(out)c.res=out
   }catch(e){
    if(this.error)c.res=await this.error(e,c);
    else if(prefix){
     console.error(e);
     c.res=c.json({error:{type:"internal_error",name:e.name,message:e.message,stack:e.stack,cause:e.cause,method:req.method,path}},500);
    }
    else c.res=c.text("Internal Server Error",500)
   }
   return c
  };
  await next(0);
  const response=c.res??await c.notFound();
  return req.method==="HEAD"?new Response(null,response):response
 }
 request(input,init,env,executionCtx){return this.fetch(input instanceof Request?input:new Request(new URL(input,"http://localhost"),init),env,executionCtx)}
}
for(const method of ["get","post","put","delete","patch","options","all","head"])Hono.prototype[method]=function(...args){return this.on(method.toUpperCase(),...args)};
Object.assign(modules.hono,{Context,Hono});
class DetailedError extends Error{constructor(message,options={}){super(message);this.name="DetailedError";Object.assign(this,options)}}
async function parseResponse(r){r=await r;if(!r.ok)throw new DetailedError(r.statusText,{status:r.status,response:r});return r.headers.get("content-type")?.includes("json")?r.json():r.text()}
function hc(url,options){
 options??={};
 const make=parts=>new Proxy(()=>{},{
  get(_,k){return make([...parts,k])},
  apply(_,t,[input={},opts={}]){const method=parts.at(-1).slice(1);const path=parts.slice(0,-1).map(p=>p.startsWith(":")&&Object.hasOwn(input.param??{},p.slice(1))?encodeURIComponent(input.param[p.slice(1)]):p);
   if(parts.at(-2)==="index")path.pop();
   const u=new URL(url.replace(/\/$/,"")+(path.length?"/"+path.join("/"):""));
   for(const [key,value] of Object.entries(input.query??{}))for(const v of [value].flat())if(v!==undefined)u.searchParams.append(key,v);
   if(method==="url")return u;
   return (opts.fetch??options.fetch??fetch)(u.href,{method:method.toUpperCase(),headers:input.header,body:JSON.stringify(input.json)})
  }
 });return make([])
}
Object.assign(modules["hono/client"],{DetailedError,hc,parseResponse});
Object.assign(modules["@floway-dev/gateway-runtime"],{
 getRuntimeLocation:go.location,userFromContext:c=>c.get("user"),sessionIdFromContext:c=>c.get("sessionId"),
 authMethodFromContext:c=>c.get("authMethod"),clientSettingsFromContext:c=>c.get("clientSettings"),
 apiKeyFromContext:c=>{if(!c.get("apiKey"))throw new Error("apiKeyFromContext: no API key on this request; this route must be reached via API-key auth");return c.get("apiKey")},
 zValidator:(target,schema)=>async(c,next)=>{
  let input;
  try{input=target==="query"?c.req.query():await c.req.json()}catch{return c.json({error:"Malformed JSON in request body"},400)}
  const r=await schema.safeParseAsync(input);
  if(!r.success)return c.json({error:r.error.issues[0].message},400);
  c.vars[target]=r.data;await next()
 }
});
`
