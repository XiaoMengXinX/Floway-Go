package host

import (
	"net/http"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const controlRoutesSource = `
const controlApps=new WeakMap(),controlContexts=new WeakSet();
class ControlHTTPException extends Error{
 constructor(status,message){super(message);this.status=status}
}
function controlCause(value){
 if(value instanceof Error)return {name:value.name,message:value.message,stack:value.stack,cause:controlCause(value.cause)};
 try{JSON.stringify(value);return value}catch{return String(value)}
}
function controlError(e,c){
 if(e instanceof ControlHTTPException)return c.json({error:e.message},e.status);
 console.error(e);
 return c.json({error:{type:"internal_error",name:e.name,message:e.message,stack:e.stack,cause:controlCause(e.cause),method:c.req.method,path:c.req.path}},500)
}
{
 const runtime=modules["@floway-dev/gateway-runtime"],validate=runtime.zValidator;
 runtime.zValidator=(target,schema)=>{
  const original=validate(target,schema);
  return async(c,next)=>{
   if(!controlContexts.has(c))return original(c,next);
   let input=Object.create(null);
   if(target==="param")input=c.req.param();
   else if(target==="header"){
    const names=new Map(Object.keys(schema.shape??{}).map(k=>[k.toLowerCase(),k]));
    for(const [key,value] of Object.entries(c.req.header()))input[names.get(key)??key]=value
   }else if(target==="query"){
    for(const [k,values] of Object.entries(c.req.queries()))if(k)input[k]=values.length===1?values[0]:values
   }else if(target==="json"||target==="form"){
    const type=c.req.header("content-type")??"";
    if(type.replace(/"(?:\\.|[^"\\])*"/g,"").includes(","))throw new ControlHTTPException(400,"Invalid Content-Type");
    if(target==="json"&&/^application\/([\w.-]+\+)?json$/i.test(type.split(";")[0].trim())){
     try{input=await c.req.json()}catch{throw new ControlHTTPException(400,"Malformed JSON in request body")}
    }else if(target==="form"&&honoFormType(type)){
     try{input=await c.req.parseBody({all:true})}catch(e){throw new ControlHTTPException(400,"Malformed FormData request. "+e.message)}
    }
   }
   const r=await schema.safeParseAsync(input);
   if(!r.success)return c.json({error:r.error.issues[0]?.message??"Invalid input"},400);
   c.vars[target]=r.data;await next()
  }
 }
}

function bindControlRoutes({id,declared,register}){
 let registered=false;
 return app=>{
  const prefix='Plugin "'+id+'" ';
  if(!declared)throw new Error(prefix+"called registerControlRoutes() without declaring contributions.controlRoutes in manifest.json.");
  if(registered)throw new Error(prefix+"called registerControlRoutes() more than once during setup().");
  if(typeof app?.fetch!=="function"||!Array.isArray(app.routes))throw new Error(prefix+"registerControlRoutes() expects a Hono instance.");
  if(!controlApps.has(app))controlApps.set(app,new ControlApp(app));
  register(controlApps.get(app));
  registered=true
 }
}
class ControlApp{
 constructor(app){this.app=app}
 fetch(req,env,executionCtx,prefix,{path,auth,reader}){
  const url=new URL(req.url);
  if(url.searchParams.has("key"))url.searchParams.delete("key");
  Object.freeze(auth.user);
  Object.freeze(auth);
  const request=new Request(url,{method:req.method,headers:req.headers,body:readBody(reader,req.signal),duplex:"half",signal:req.signal});
  if(!this.router){
   this.router=new Hono().route("/",this.app);
   this.router.onError(this.app.error??controlError)
  }
  // Each request has a relative routing path and a full, sanitized URL.
  const router=Object.create(this.router);
  const setup={handler:async(c,next)=>{controlContexts.add(c);c.env=undefined;c.req.path=path;await next()}};
  router.matching=method=>[setup,...this.router.matching(method,path)];
  return router.fetch(request,undefined,undefined,"",{auth})
 }
}
`

type ControlRoutes struct{ app *Reference }

func ControlRoutesCallback(id string, declared bool, register func(ControlRoutes)) any {
	return object("id", id, "declared", declared, "register", RegistrationCallback(func(v any) { register(ControlRoutes{app: v.(*Reference)}) }))
}

func (routes *ControlRoutes) Prepare(r *http.Request, auth *jsonx.Object) (http.Handler, error) {
	ctx := r.Context()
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
	var reader *jsonx.Object
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Body != http.NoBody {
		reader = streamReader(ctx, r.Body)
	}
	path := "/"
	if parts := strings.SplitN(gw.RequestPath(r), "/", 6); len(parts) == 6 {
		path += parts[5]
	}
	var abort routeAbort
	init := object("method", r.Method, "headers", headers)
	v, err := routes.app.realm.run(ctx, "request", routes.app, url.String(), init, jsonx.NewObject(), "", object("path", path, "auth", auth, "reader", reader), callback(abort.watch))
	status, header, body, err := routeResponse(ctx, &abort, v, err)
	if err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for name, values := range header {
			for _, value := range values {
				w.Header().Add(name, value)
			}
		}
		w.WriteHeader(status)
		gw.WriteResponseStream(w, body)
	}), nil
}
