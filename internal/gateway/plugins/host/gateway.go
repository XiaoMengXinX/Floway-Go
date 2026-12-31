package host

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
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
	return object("seed", repo.SeedAdminUserID,
		"shortId", unary(gw.ShortID), "sqlRepo", callback(newSQLRepo),
		"fetch", callback(func(context.Context, []any) (any, error) { return fetcher(platform.Fetcher()), nil }),
		"negotiate", callback(func(_ context.Context, a []any) (any, error) {
			return gw.NegotiateContentEncoding(str(a[0]), stringsOf(asArray(a[1]))), nil
		}),
		"encoded", callback(func(_ context.Context, a []any) (any, error) {
			init := asObject(a[2])
			data := a[1]
			if text, ok := data.(string); ok {
				data = json.RawMessage(text)
			}
			r, err := gw.EncodedJSONResponse(httpHeaders(a[0]), data, gw.ResponseInit{Status: integer(init.Field("status")), StatusText: str(init.Field("statusText")), Header: httpHeaders(init.Field("headers"))})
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

const gatewaySource = repoSQLSource + `
const gw=go.gateway;
const RT=modules["@floway-dev/gateway-runtime"];
Object.assign(RT,{
 shortId:prefix=>gw.shortId(String(prefix)),negotiateContentEncoding:gw.negotiate,
 getRuntimeInfo:request=>({kind:go.platform.getRuntimeKind(),runtimeLocation:go.location()}),
 effectiveUpstreamIdsFromContext:c=>c.get("effectiveUpstreamIds")??null,
 gatewayRuntimeBindingsFromContext:c=>c.env.bindings,
 encodedJsonResponse:async(h,data,init)=>{
  const text=stringify(data,rawJSONReplacer);
  init??={};
  const r=gw.encoded([...h],text,{...init,headers:[...new Headers(init.headers)]});
  return new Response(r.body,r)
 },
 internalErrorResponse:(c,e)=>c.json({error:{type:"internal_error",name:e.name,message:e.message,stack:e.stack,cause:e.cause,method:c.req.method,path:c.req.path}},500)
});
const repoAccounts=new WeakMap();
function installRepo(target,db,bindings){
 target.db=db;
 Object.assign(target,bindings.stores);
 repoAccounts.set(target,bindings);
 installUpstreamWrites(target.upstreams);
 const models=Object.getPrototypeOf(target.upstreamModels);
 const resolve=models.resolve;
 models.resolve=async input=>{
  const rows=await resolve(input),byId=new Map();
  for(const row of rows){
   const {id}=row.upstream;
   if(!byId.has(id))byId.set(id,row.upstream);
   else row.upstream=byId.get(id)
  }
  return rows
 };
 const items=Object.getPrototypeOf(target.openaiResponsesItems);
 const insertMany=items.insertMany;
 items.insertMany=async(rows,cutoff,source)=>insertMany(rows,cutoff,source==null?undefined:repoFilesAdapter(source));
 return target
}
class SqlRepo{
 constructor(db,files){
  installRepo(this,db,pluginRepoBindings(db,files))
 }
 async readUserDirectory(){return repoAccounts.get(this).readUserDirectory()}
 async restoreUsers(input){await repoAccounts.get(this).restoreUsers(input)}
}
// Only the process repo should keep its JS wrapper alive between requests.
const nativeRepos=new Set();
function nativeRepo(load){
 const live=[];
 for(const ref of nativeRepos){
  const db=ref.deref();
  if(db)live.push(db);else nativeRepos.delete(ref)
 }
 const bindings=load(...live.map(db=>repoAccounts.get(db).handle));
 if(typeof bindings==="number")return live[bindings];
 const db=installRepo(Object.create(SqlRepo.prototype),bindings.stores,bindings);
 nativeRepos.add(new WeakRef(db));
 return db
}
let repo,currentRepo;
Object.assign(modules["@floway-dev/gateway-repo"],{SqlRepo,SEED_ADMIN_USER_ID:gw.seed,getRepo(){
 if(repo)return repo;
 currentRepo=nativeRepo(go.repo);
 return currentRepo
}});
globalThis.fetch=(input,init)=>gw.fetch()(input,init);
const baseFields={
 name:z.string().min(1),enabled:z.boolean().exactOptional(),usage_refresh_interval_minutes:z.number().int().nonnegative().exactOptional(),
 sort_order:z.never({error:"New upstreams always append after the current order."}).exactOptional(),
 option_overrides:cp.optionOverridesSchema.exactOptional(),disabled_public_model_ids:cp.disabledPublicModelIdsSchema.exactOptional(),
 proxy_fallback_list:cp.proxyFallbackListSchema.exactOptional(),model_prefix:cp.modelPrefixSchema.exactOptional(),hue:cp.upstreamHueSchema
};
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
	var load any
	if db := b.Repo; db != nil {
		load = callback(func(_ context.Context, cached []any) (any, error) {
			return nativeRepo(db, cached), nil
		})
	}
	return object("repo", load, "fileStore", goHandle{b.FileStore}, "dumpStore", goHandle{b.DumpStore}, "dumpBroker", goHandle{b.DumpBroker}, "imageProcessor", goHandle{b.ImageProcessor}, "externalResourceFetcher", goHandle{b.ExternalResourceFetcher})
}

func nativeRepo(db *repo.Repo, cached []any) any {
	for i, handle := range cached {
		if handle.(goHandle).value == db {
			return i
		}
	}
	instance := repoInstance(db)
	instance.Set("handle", goHandle{db})
	return instance
}

type goHandle struct{ value any }
