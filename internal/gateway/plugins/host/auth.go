package host

import (
	"bytes"
	"context"
	"net/http"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type authResponse struct {
	header http.Header
	status int
	bytes.Buffer
}

func (w *authResponse) Header() http.Header { return w.header }
func (w *authResponse) WriteHeader(n int)   { w.status = n }

func authFailure(f *gw.AuthFailure) any {
	if f == nil {
		return nil
	}
	return object("status", f.Status, "reason", f.Reason, "message", f.Message)
}
func authVars(ctx context.Context) *jsonx.Object {
	env := jsonx.NewObject()
	if user, err := gw.UserFromContext(ctx); err == nil && user != nil {
		env.Set("user", userObject(user))
	}
	if key, err := gw.APIKeyFromContext(ctx); err == nil {
		o := object("id", key.ID, "userId", key.UserID, "name", key.Name, "key", key.Key, "serverSecret", key.ServerSecret, "createdAt", key.CreatedAt, "upstreamIds", nil, "enabled", key.Enabled, "deletedAt", nil, "dumpRetentionSeconds", nil)
		set(o, "lastUsedAt", key.LastUsedAt)
		set(o, "deletedAt", key.DeletedAt)
		set(o, "dumpRetentionSeconds", key.DumpRetentionSeconds)
		if key.UpstreamIDs != nil {
			o.Set("upstreamIds", key.UpstreamIDs)
			env.Set("effectiveUpstreamIds", key.UpstreamIDs)
		}
		env.Set("apiKey", o)
	}
	if method, err := gw.AuthMethodFromContext(ctx); err == nil {
		env.Set("authMethod", method)
	}
	if session := gw.SessionIDFromContext(ctx); session != "" {
		env.Set("sessionId", session)
	}
	if settings, err := gw.ClientSettingsFromContext(ctx); err == nil && settings != nil {
		env.Set("clientSettings", settings.Object())
	}
	return env
}
func authenticate(ctx context.Context, a []any) (any, error) {
	db, err := repo.Get()
	if err != nil {
		return nil, err
	}
	switch a[0] {
	case "admin":
		user, err := gw.ResolveAuthenticatedAdminKey(ctx, db, str(a[1]))
		return userObject(user), err
	case "api":
		vars, failure, err := gw.ResolveAuthenticatedAPIKey(ctx, db, str(a[1]))
		if err != nil {
			return nil, err
		}
		if failure != nil {
			return object("ok", false, "failure", authFailure(failure)), nil
		}
		result := authVars(gw.WithAuth(ctx, vars))
		result.Set("ok", true)
		return result, nil
	}
	req, err := http.NewRequestWithContext(ctx, str(a[1]), str(a[2]), nil)
	if err != nil {
		return nil, err
	}
	req.Header = httpHeaders(a[3])
	if a[0] == "control" {
		w := &authResponse{header: make(http.Header)}
		var vars *jsonx.Object
		err = gw.ControlPlaneAuthMiddleware(db, func(_ http.ResponseWriter, r *http.Request) error {
			vars = authVars(r.Context())
			return nil
		})(w, req)
		if err != nil {
			return nil, err
		}
		if vars == nil {
			return object("status", w.status, "body", w.String(), "type", w.header.Get("Content-Type")), nil
		}
		return object("vars", vars), nil
	}
	r, failure, err := gw.AuthenticateDataPlaneRequest(req, db)
	if err != nil {
		return nil, err
	}
	if failure != nil {
		return object("failure", authFailure(failure)), nil
	}
	return object("vars", authVars(r.Context())), nil
}

const authSource = `
let resolveBackground=c=>p=>{
 const task=p.catch(e=>console.error("[background]",e));
 c.env?.schedule?.(()=>task)
};
let resolveBindings=c=>c.env.bindings,resolveUpgrade=null;
const requiredAuth=(c,k,message)=>{
 const v=c.get(k);if(v==null)throw new Error(message);return v
};
Object.assign(RT,{
 initBackgroundSchedulerResolver:fn=>{resolveBackground=fn},initGatewayRuntimeBindingsResolver:fn=>{resolveBindings=fn},initWebSocketUpgradeResolver:fn=>{resolveUpgrade=fn},
 webSocketUpgradeResolver:()=>resolveUpgrade,
 gatewayRuntimeBindingsFromContext(c){
  if(!resolveBindings)throw new Error("GatewayRuntimeBindings resolver not initialized — call initGatewayRuntimeBindingsResolver() at platform startup");
  return resolveBindings(c)
 },
 backgroundSchedulerFromContext(c){
  if(!resolveBackground)throw new Error("Background scheduler resolver not initialized — call initBackgroundSchedulerResolver() first");
  return resolveBackground(c)
 },
 userFromContext:c=>requiredAuth(c,"user","userFromContext: no authenticated user on this request"),
 authMethodFromContext:c=>requiredAuth(c,"authMethod","authMethodFromContext: no authentication method on this request"),
 clientSettingsFromContext:c=>requiredAuth(c,"clientSettings","clientSettingsFromContext: no client settings on this request; this route must be reached via API-key auth"),
 effectiveUpstreamIdsFromContext:c=>c.get("apiKey")?.upstreamIds??null,
 async authenticateDataPlaneRequest(c){
  const r=await go.auth("data",c.req.method,c.req.url,[...c.req.raw.headers]);
  if(r.failure)return r.failure;
  Object.assign(c.var,r.vars);return null
 },
 async controlPlaneAuthMiddleware(c,next){
  const r=await go.auth("control",c.req.method,c.req.url,[...c.req.raw.headers]);
  if(!r.vars)return c.body(r.body||null,r.status,{"content-type":r.type});
  Object.assign(c.var,r.vars);return next()
 },
 async resolveAuthenticatedAdminKey(c,repository,key){return go.auth("admin",key)},
 async resolveAuthenticatedApiKey(repository,key){return go.auth("api",key)}
});
`
