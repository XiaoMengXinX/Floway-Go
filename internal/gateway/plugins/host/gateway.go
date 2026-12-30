package host

import (
	"context"
	"net/http"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
)

func httpHeaders(v any) http.Header {
	h := http.Header{}
	for _, e := range asArray(v).All() {
		pair := asArray(e)
		h.Add(str(pair.At(0)), str(pair.At(1)))
	}
	return h
}
func gatewayBindings() *jsonx.Object {
	base := jsonx.NewObject()
	for _, f := range cp.UpstreamBaseFields {
		base.Set(f.Name, object("run", nativeSchema(f.Schema), "optional", f.Schema.Optional()))
	}
	return object("base", base, "seed", repo.SeedAdminUserID,
		"shortId", unary(gw.ShortID),
		"fetch", callback(func(context.Context, []any) (any, error) { return fetcher(platform.Fetcher()), nil }),
		"negotiate", callback(func(_ context.Context, a []any) (any, error) {
			return gw.NegotiateContentEncoding(str(a[0]), stringsOf(asArray(a[1]))), nil
		}),
		"encoded", callback(func(_ context.Context, a []any) (any, error) {
			init := asObject(a[2])
			r, err := gw.EncodedJSONResponse(httpHeaders(a[0]), a[1], gw.ResponseInit{Status: integer(init.Field("status")), StatusText: str(init.Field("statusText")), Header: httpHeaders(init.Field("headers"))})
			if err != nil {
				return nil, err
			}
			headers := jsonx.NewArray()
			for k, list := range r.Header {
				for _, v := range list {
					headers.Append(jsonx.NewArray(k, v))
				}
			}
			return object("status", r.Status, "statusText", r.StatusText, "headers", headers, "body", r.Body), nil
		}))
}
func userObject(user *repo.User) *jsonx.Object {
	if user == nil {
		return nil
	}
	return object("id", user.ID, "username", user.Username, "isAdmin", user.IsAdmin, "createdAt", user.CreatedAt)
}
func repoUsers(db *repo.Repo) *jsonx.Object {
	return object("getById", asyncCallback(func(ctx context.Context, a []any) (any, error) {
		u, err := db.Users.GetByID(ctx, int64(integer(a[0])))
		return userObject(u), err
	}))
}
func repoPlugins(db *repo.Repo) *jsonx.Object {
	return object("getById", asyncCallback(func(ctx context.Context, a []any) (any, error) {
		plugin, err := db.Plugins.GetByID(ctx, str(a[0]))
		if err != nil || plugin == nil {
			return nil, err
		}
		return object("id", plugin.ID, "name", plugin.Name, "version", plugin.Version, "sha256", plugin.SHA256, "archiveKey", plugin.ArchiveKey, "manifestJson", plugin.ManifestJSON, "enabled", plugin.Enabled, "createdAt", plugin.CreatedAt, "updatedAt", plugin.UpdatedAt), nil
	}))
}

const gatewaySource = `
const gw=go.gateway;
const RT=modules["@floway-dev/gateway-runtime"];
Object.assign(RT,{
 shortId:prefix=>gw.shortId(String(prefix)),negotiateContentEncoding:gw.negotiate,
 getRuntimeInfo:request=>({kind:go.platform.getRuntimeKind(),runtimeLocation:go.location()}),
 effectiveUpstreamIdsFromContext:c=>c.get("effectiveUpstreamIds")??null,
 gatewayRuntimeBindingsFromContext:c=>c.env.bindings,
 encodedJsonResponse:async(h,data,init)=>{init??={};const r=gw.encoded([...h],data,{...init,headers:[...new Headers(init.headers)]});return new Response(r.body,r)},
 internalErrorResponse:(c,e)=>c.json({error:{type:"internal_error",name:e.name,message:e.message,stack:e.stack,cause:e.cause,method:c.req.method,path:c.req.path}},500)
});
const restoreAccounts=new WeakMap();
class SqlRepo{
 constructor(db,files){Object.assign(this,db);this.db=db}
 async restoreUsers(input){await restoreAccounts.get(this)(input)}
}
let repo,currentRepo;
Object.assign(modules["@floway-dev/gateway-repo"],{SqlRepo,SEED_ADMIN_USER_ID:gw.seed,getRepo(){
 if(repo)return repo;
 const db=go.repo();
 if(db){currentRepo=new SqlRepo(db.stores);restoreAccounts.set(currentRepo,db.restoreUsers)}
 return currentRepo
}});
globalThis.fetch=(input,init)=>gw.fetch()(input,init);
cp.upstreamRecordEnvelope.shape={id:z.string(),kind:z.string(),config:z.unknown(),state:z.unknown(),proxy_fallback_list:cp.proxyFallbackListSchema.optional()};
const baseFields=Object.fromEntries(Object.entries(gw.base).map(([k,s])=>[k,new ZodType(s.run,s.optional)]));
cp.createUpstreamControlPlaneRegistry=entries=>{
 const byKind=new Map(entries.map(r=>[r.kind,r]));
 return {kinds:()=>[...byKind.keys()],list:()=>[...byKind.values()],find:k=>byKind.get(k),has:k=>byKind.has(k),get:k=>{
  if(!byKind.has(k))throw new Error('Upstream "'+k+'" is not registered in upstreamControlPlaneRegistry');
  return byKind.get(k)
 }}
};
cp.validateCreateUpstreamBody=(registry,v)=>{
 if(!cp.isRecord(v))return {ok:false,error:"Request body must be a JSON object"};
 const r=registry.find(v.kind);
 if(!r)return {ok:false,error:"kind must be one of: "+registry.kinds().join(", ")};
 const parsed=z.object({kind:z.literal(v.kind),...baseFields,...r.createBodyFields}).safeParse(v);
 return parsed.success?{ok:true,data:parsed.data}:{ok:false,error:parsed.error.issues[0].message}
};
`

// WithBindings makes the per-request gateway dependencies available to routes.
func WithBindings(ctx context.Context, b *gw.Bindings) context.Context {
	return gw.WithBindings(ctx, b)
}

func routeBindings(b *gw.Bindings) *jsonx.Object {
	return object("repo", goHandle{b.Repo}, "fileStore", goHandle{b.FileStore}, "dumpStore", goHandle{b.DumpStore}, "dumpBroker", goHandle{b.DumpBroker}, "imageProcessor", goHandle{b.ImageProcessor}, "externalResourceFetcher", goHandle{b.ExternalResourceFetcher})
}

type goHandle struct{ value any }

func stores(db *repo.Repo) *jsonx.Object {
	return object("webSearchUsage", goHandle{db.WebSearchUsage}, "performance", goHandle{db.Performance},
		"usage", goHandle{db.Usage}, "upstreamResponsesState", goHandle{db.UpstreamResponsesState}, "openaiResponsesSnapshots", goHandle{db.OpenAIResponsesSnapshots},
		"openaiResponsesItems", goHandle{db.OpenAIResponsesItems}, "spilledFiles", spilledFiles(db.SpilledFiles), "expirationSweeps", goHandle{db.ExpirationSweeps},
		"passkeys", passkeys(db.Passkeys), "passkeyChallenges", passkeyChallenges(db.PasskeyChallenges),
		"singleSignOn", singleSignOn(db.SingleSignOn), "externalIdentities", goHandle{db.ExternalIdentities},
		"userPreferences", goHandle{db.UserPreferences}, "groups", goHandle{db.Groups}, "accessRecords", goHandle{db.AccessRecords}, "sessions", goHandle{db.Sessions},
		"apiKeys", goHandle{db.APIKeys}, "siteSettings", siteSettings(db.SiteSettings), "clientSettings", goHandle{db.ClientSettings}, "webSearchConfig", goHandle{db.WebSearchConfig},
		"proxies", goHandle{db.Proxies}, "proxyBackoffs", goHandle{db.ProxyBackoffs}, "modelAliases", goHandle{db.ModelAliases},
		"scheduledMaintenance", goHandle{db.ScheduledMaintenance}, "agentSetup", goHandle{db.AgentSetup},
		"upstreamModels", goHandle{db.UpstreamModels}, "upstreamMetrics", goHandle{db.UpstreamMetrics}, "plugins", repoPlugins(db), "users", repoUsers(db))
}
