package host

const honoSource = `
const {Context,Hono}=bundleh;
Object.assign(modules.hono,{Context,Hono});
Object.assign(modules["hono/client"],bundleh.client);
function setHonoVars(c,vars){
 for(const [key,value] of Object.entries(vars))c.set(key,value)
}
function actionRoute(app,method,path){
 const [matches]=app.router.match(method==="HEAD"?"GET":method,path);
 for(const [[,route]] of matches){
  if(route.method!=="ALL"||!["*","/*"].includes(route.path))return route.method+" "+route.path
 }
 return null
}
const actionBase="/api/upstreams/";
class ActionApp{
 constructor(app){
  this.local=app;
  this.mounted=new Hono().onError(controlError);
  this.mounted.use((c,next)=>{
   setHonoVars(c,c.env.variables);
   c.env=c.env.runtime;
   return next()
  });
  this.mounted.route(actionBase+":kind",app)
 }
 get router(){return this.local.router}
 fetch(request,runtime,variables){
  if(!this.mounted.getPath(request).startsWith(actionBase))return this.local.fetch(request,runtime);
  return this.mounted.fetch(request,{runtime,variables})
 }
}
Object.assign(modules["@floway-dev/gateway-runtime"],{
 zValidator:(target,schema)=>bundleh.zValidator(target,schema,(result,c)=>{
  if(!result.success)return c.json({error:result.error.issues[0]?.message??"Invalid input"},400)
 }),
 getRuntimeLocation:go.location,userFromContext:c=>c.get("user"),sessionIdFromContext:c=>c.get("sessionId"),
 authMethodFromContext:c=>c.get("authMethod"),clientSettingsFromContext:c=>c.get("clientSettings"),
 apiKeyFromContext:c=>{if(!c.get("apiKey"))throw new Error("apiKeyFromContext: no API key on this request; this route must be reached via API-key auth");return c.get("apiKey")}
});
`
