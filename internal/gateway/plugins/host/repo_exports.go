package host

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func storedItem(v any) repo.StoredOpenAIResponsesItem {
	o := asObject(v)
	t, _ := jsonx.ReadFinite(o.Field("refreshedAt"))
	return repo.StoredOpenAIResponsesItem{ID: textField(o, "id"), APIKeyID: textField(o, "apiKeyId"), Payload: obj(o, "payload"), ItemHash: textField(o, "itemHash"), RefreshedAt: t}
}
func bucket(v any) repo.OverviewBucket {
	o := asObject(v)
	offset, _ := jsonx.ReadFinite(o.Field("timezoneOffsetMinutes"))
	return repo.OverviewBucket{Origin: textField(o, "origin"), Hours: int64(integer(o.Field("hours"))), Calendar: textField(o, "calendar"), TimezoneOffsetMinutes: offset}
}
func repoHelpers() *jsonx.Object {
	return object(
		"OPENAI_RESPONSES_REFRESH_GRANULARITY_MS", repo.OpenAIResponsesRefreshGranularityMS,
		"SPILLED_FILE_STAGE_GRACE_MS", repo.SpilledFileStageGraceMS,
		"groupNameKey", unary(repo.GroupNameKey),
		"deriveServerSecretSubkey", callback(func(_ context.Context, a []any) (any, error) {
			return repo.DeriveServerSecretSubkey(str(a[0]), repo.ServerSecretDomain(str(a[1])))
		}),
		"generateServerSecret", callback(func(context.Context, []any) (any, error) { return repo.GenerateServerSecret(), nil }),
		"parseServerSecret", callback(func(_ context.Context, a []any) (any, error) {
			label := "serverSecret"
			if len(a) > 1 && a[1] != jsonx.Undefined {
				label = str(a[1])
			}
			return repo.ParseServerSecret(str(a[0]), label)
		}),
		"overviewBucketId", callback(func(_ context.Context, a []any) (any, error) { return bucket(a[0]).ID(str(a[1])) }),
		"overviewBucketKey", callback(func(_ context.Context, a []any) (any, error) { return bucket(a[0]).Key(str(a[1])) }),
		"quantizeOpenAIResponsesRefreshedAt", callback(func(_ context.Context, a []any) (any, error) {
			t, _ := jsonx.ReadFinite(a[0])
			return repo.QuantizeOpenAIResponsesRefreshedAt(t)
		}),
		"openaiResponsesStateCutoff", callback(func(_ context.Context, a []any) (any, error) {
			at, _ := jsonx.ReadFinite(a[0])
			retention, _ := jsonx.ReadFinite(a[1])
			return repo.OpenAIResponsesStateCutoff(at, retention)
		}),
		"scopedOpenAIResponsesKey", callback(func(_ context.Context, a []any) (any, error) {
			return repo.ScopedOpenAIResponsesKey(str(a[0]), str(a[1])), nil
		}),
		"createOpenAIResponsesContentHasher", callback(contentHasher),
		"compareOpenAIResponsesItemsByFreshness", callback(func(_ context.Context, a []any) (any, error) {
			return repo.CompareOpenAIResponsesItemsByFreshness(storedItem(a[0]), storedItem(a[1])), nil
		}))
}

const repoSource = `
function storedJSON(value){
 if(value===null||typeof value!=="object")return value;
 if(Array.isArray(value))return value.map(storedJSON);
 if(value instanceof Set)return Array.from(value,storedJSON).sort();
 return Object.fromEntries(Object.keys(value).sort().map(k=>[k,storedJSON(value[k])]).filter(([,v])=>v!==undefined))
}
function manualModelRows(items){
 if(!Array.isArray(items)){
  if(!(items.length>0))return [];
  if(typeof items.slice!=="function")throw new TypeError("items.slice is not a function");
  items=items.slice(0);
  if(typeof items.map!=="function")throw new TypeError("group.map is not a function")
 }
 return items.map(m=>{
  if(m==null)throw new TypeError("Cannot read properties of "+m+" (reading 'upstreamModelId')");
  return {upstreamModelId:m.upstreamModelId,publicModelId:m.publicModelId?.trim()||m.upstreamModelId,
   kind:m.kind,configJson:stringify(storedJSON(m))}
 })
}
function installUpstreamWrites(store){
 const methods=Object.getPrototypeOf(store);
 for(const name of ["insert","insertAtEnd","replace"]){
  const write=methods[name];
  methods[name]=async input=>{
   const args={...input};
   if(args.manualModels!==undefined&&(name!=="replace"||args.manualModels!==null))args.manualModels=manualModelRows(args.manualModels);
   args.upstream={...args.upstream};
   args.upstream.config=storedJSON(args.upstream.config);
   args.upstream.state=storedJSON(args.upstream.state);
   if(name==="replace"){
    args.previous={...args.previous};
    args.previous.state=storedJSON(args.previous.state)
   }
   return write(args)
  }
 }
}
Object.assign(modules["@floway-dev/gateway-repo"],go.repoHelpers,{
 initRepo(db){repo=db},
 cloneStoredOpenAIResponsesItem:item=>({...item,payload:J.cloneJsonValue(item.payload)}),
 cloneStoredOpenAIResponsesSnapshot:s=>({...s,itemIds:[...s.itemIds]}),
 serializeStoredConfig:v=>JSON.stringify(storedJSON(v??null)),
 serializeStoredState:v=>v==null?null:JSON.stringify(storedJSON(v)),
 parseUpstreamKind(id,value){try{const k=value??"";US.assertUpstreamKind(k);return k}catch(cause){throw new Error("Invalid upstream kind for "+id,{cause})}},
 parseUpstreamHue(id,value){try{return US.normalizeUpstreamHue(value)}catch(cause){throw new Error("Invalid upstream hue for "+id,{cause})}}
});
`
