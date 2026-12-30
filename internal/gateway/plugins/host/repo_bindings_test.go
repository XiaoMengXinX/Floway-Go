package host

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
)

func runRepoScript(t *testing.T, script string, extra ...any) {
	t.Helper()
	ctx := t.Context()
	fn, err := testRealm(t).run(ctx, "evaluate", `(async (h,...extra)=>{
 const api=h("@floway-dev/gateway-repo");
 const {createUpstreamRuntimeRepo}=h("@floway-dev/upstream");
 const eq=(actual,expected)=>{
  if(JSON.stringify(actual)!==JSON.stringify(expected))throw new Error(JSON.stringify({actual,expected}))
 };
 `+script+`})`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Call(ctx, &Function{fn.(*Reference)}, nil, append([]any{ServerImport}, extra...)...); err != nil {
		t.Fatal(err)
	}
}

func initRepoFixture(t *testing.T) *repo.Repo {
	t.Helper()
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = migrations.Apply(t.Context(), db, migrations.Files); err != nil {
		t.Fatal(err)
	}
	store := repo.New(db, repo.Options{})
	repo.Init(store)
	t.Cleanup(func() { repo.Init(nil) })
	return store
}

func TestRepoMetricObservations(t *testing.T) {
	store := initRepoFixture(t)
	runRepoScript(t, `
 const db=api.getRepo(), runtime=createUpstreamRuntimeRepo(db);
 eq(db instanceof api.SqlRepo && db===api.getRepo() && db.upstreams===runtime.upstreams,true);
 const metrics=db.upstreamMetrics;
 eq(await runtime.recordUpstreamMetric("u","usage",{},1,60000),undefined);
 await runtime.recordUpstreamMetric("u","usage",{z:"x",a:2},3.5,60500);
 await runtime.recordUpstreamMetric("u","usage",{a:2,z:"x"},7,60100);
 const first={upstreamId:"u",name:"usage",timestamp:60000,value:1,labels:{}};
 const second={...first,timestamp:60500,value:3.5,labels:{a:2,z:"x"}};
 eq(await metrics.listAll(),[first,second]);
 eq(await metrics.query("u",60000,60500,60000),[first]);
 await metrics.set({...second,timestamp:60300,value:2});
 eq(await metrics.query("u",60000,120000,60000),[first,{...second,timestamp:60300,value:2}]);
 for(const [args,message] of [
  [["u","usage",{},Infinity,1],"Invalid upstream metric observation"],
  [["u","usage",{},1,-1],"Invalid upstream metric observation"],
  [["u","usage",{},1,0.5],"Invalid upstream metric observation"],
  [["u","usage",null,1,1],"Upstream metric labels must be an object"],
  [["u","usage",{nested:{}},1,1],"Upstream metric labels must be flat JSON values"]
 ]){
  let error;
  try{await runtime.recordUpstreamMetric(...args)}catch(e){error=e}
  eq([error instanceof TypeError,error?.message],[true,message])
 }
 await metrics.deleteAll();
 eq(await metrics.listAll(),[]);
 await runtime.recordUpstreamMetric("u","usage",{},1,60000);
 `)
	rows, err := store.UpstreamMetrics.ListAll(t.Context())
	if err != nil || len(rows) != 1 || rows[0].Value != 1 || rows[0].Timestamp != 60000 {
		t.Fatalf("stored samples %v, %v", rows, err)
	}
}

func TestRepoUpstreamsAndModels(t *testing.T) {
	initRepoFixture(t)
	runRepoScript(t, `
 const {upstreams:u,upstreamModels:m}=api.getRepo();
 const upstream={id:"u",kind:"custom",name:"example",enabled:true,usageRefreshIntervalMinutes:5,sortOrder:2,
  createdAt:"a",updatedAt:"b",config:{name:"cfg"},state:null,optionOverrides:{},disabledPublicModelIds:[],proxyFallbackList:[],modelPrefix:null,hue:30};
 const raw={kind:"generation",upstreamModelId:"raw",endpoints:{}};
 const manual={source:"manual",model:{...raw,id:"one"}};
 const auto={source:"auto",model:{...raw,id:"two"}};
 const inserted=await u.insert({upstream,manualModels:[raw],modelsWrite:{models:[auto,manual],cacheAction:{kind:"set-fresh",revision:3,fetchedAt:42}}});
 eq(await u.list(),[inserted]);
 eq(await u.listIds(),["u"]);
 eq(await u.getById("u"),inserted);
 eq(await u.getMetaByIds(["gone","u","u"]),await u.listMeta());
 eq(inserted.modelsCache,{revision:3,fetchedAt:42,lastError:null});
 eq((await u.listEnabledModelsCacheRows())[0].modelsCache,inserted.modelsCache);
 eq(await u.getById("missing"),null);
 eq((await m.listByUpstream("u")).map(e=>e.source),["manual","auto"]);
 eq((await m.listByUpstream("u",{source:"auto"})).map(e=>e.model.id),["two"]);
 eq((await m.getByKey("u","one","generation")).upstreamModelId,"raw");
 eq([...(await m.countActiveByUpstream())],[["u",2]]);
 eq([...(await m.countActiveByUpstream([]))],[]);
 eq([...(await m.listManualModelsByUpstreams(["v","u","v"]))].map(([k,v])=>[k,v.length]),[["v",0],["u",1]]);
 const matches=await m.resolve({modelIds:["one","two"],upstreamIds:null});
 eq(matches.length,2);
 eq(matches[0].upstream===matches[1].upstream,true);
 const catalog=await m.listCatalog({});
 eq(catalog.modelsByUpstream.get("u").length,2);
 eq((await m.listCatalog({include:[]})).upstreams,[]);
 await u.saveState("u",(state,version)=>({version}));
 const replaced=await u.replace({previous:inserted,upstream:{...inserted,name:"new"}});
 eq(replaced.state,{version:inserted.version});
 eq(await u.replace({previous:inserted,upstream}),null);
 eq(await u.delete("u"),true);
 eq(await m.listByUpstream("u"),[]);
 `)
}

func TestRepoDirectoryPluginsAndProxies(t *testing.T) {
	initRepoFixture(t)
	runRepoScript(t, `
 const db=api.getRepo(),{users,plugins,proxies,groups}=db;
 const user=await users.createNewUser({username:"Delta",isAdmin:false,email:"delta@example.test",passwordHash:null,createdAt:"t",deletedAt:null});
 const group=await groups.create("operators",23);
 await users.save(user,[group.id]);
 eq((await users.list()).at(-1),user);
 eq(await users.findByEmail("DELTA@example.test"),user);
 const snapshot=await db.readUserDirectory();
 eq(snapshot.users,await users.list());
 eq(snapshot.groups,[group]);
 eq(snapshot.memberships.map(m=>[m.groupId,m.userId]),[[group.id,user.id]]);
 eq([...(await groups.listIdsByUserIds([999,user.id,999]))],[[999,[]],[user.id,[group.id]]]);
 await users.save(user,[]);
 eq([...(await groups.listMemberships())],[]);
 const plugin={id:"p",name:"test",version:"1",sha256:"s",archiveKey:"plugins/p",manifestJson:"{}",enabled:true,
  archiveIncompatible:false,archiveDiagnosticsJson:null,serverStatus:"failed",serverDiagnosticsJson:"[]",serverCompatFingerprint:"fp",createdAt:"a",updatedAt:"b"};
 eq(await plugins.insert(plugin),true);
 eq(await plugins.list(),[plugin]);
 eq(await plugins.updateEvaluation("p","wrong",{}),false);
 eq(await plugins.getById("p"),plugin);
 eq(await proxies.getById("missing"),null);
 const proxy=await proxies.insert({id:"p",name:"proxy",url:"http://example.test",dialTimeoutSeconds:1.5});
 eq(await proxies.getById("p"),proxy);
 const patch=await proxies.patch("p",{dialTimeoutSeconds:null});
 eq([patch.urlChanged,patch.record.url,patch.record.dialTimeoutSeconds],[false,proxy.url,null]);
 eq(await proxies.patch("missing",{}),null);
 eq(await db.externalIdentities.listAll(),[]);
 eq((await db.accessRecords.list())[0].principal.kind,"user");
 eq(await db.clientSettings.getEffectiveLayers(1,"missing"),{global:{},user:{},key:{}});
 eq(await db.agentSetup.renewLease({userId:1,token:"missing",expiresAt:1}),{status:"missing"});
 `)
}

func TestRepoSQLConstructor(t *testing.T) {
	runRepoScript(t, `
 const calls=[],failure=new Error("storage error");
 const driver={prepare(sql){
  return {
   bind(...args){calls.push([sql,args]);return this},
   async run(){if(calls.at(-1)[1][0]==="bad")throw failure;return {meta:{changes:1}}},
   async all(){return {results:[{name:"remote",id:"x",url:"http://example.test",created_at:"a",updated_at:"b",dial_timeout_seconds:null}]}}
  }
 }};
 const db=new api.SqlRepo(driver);
 eq(db.db===driver,true);
 eq(calls.length,0);
 const empty=new api.SqlRepo({});
 const stores=Object.keys(empty).filter(k=>k!=="db");
 eq(stores.length,30);
 for(const k of stores){
  eq(Object.keys(empty[k]),[]);
  eq(typeof Object.values(Object.getPrototypeOf(empty[k]))[0],"function")
 }
 for(const [run,label] of [
  [()=>empty.restoreUsers({mode:"merge",users:[],externalIdentities:[],passkeys:[]}),"restoreUsers"],
  [()=>empty.groups.restore([{id:1}]),"groups.restore"],
  [()=>empty.externalIdentities.provisionUser({}),"externalIdentities.provisionUser"]
 ]){
  let error;
  try{await run()}catch(e){error=e}
  eq(error?.message,label+" requires atomic SQL batch support")
 }
 eq(await empty.groups.restore([]),undefined);
 const rt=createUpstreamRuntimeRepo(db);
 await rt.recordUpstreamMetric("u","usage",{},1,60000);
 eq(calls[0][0].includes("INSERT INTO upstream_metrics"),true);
 eq(calls[0][1],["u","usage","{}",1,60000,1]);
 let error;
 try{await rt.recordUpstreamMetric("bad","usage",{},1,60000)}catch(e){error=e}
 eq(error===failure,true);
 eq(await db.proxies.getById("x"),{id:"x",name:"remote",url:"http://example.test",createdAt:"a",updatedAt:"b",dialTimeoutSeconds:null});
 api.initRepo(db);
 eq(api.getRepo()===db,true);
 `)
}

func TestRepoMonitoringAndResponseState(t *testing.T) {
	initRepoFixture(t)
	runRepoScript(t, `
 const db=api.getRepo(), hour="2026-07-12T00";
 const row={keyId:"k",model:"m",upstream:"u",hour,pricingSelector:{},requests:1,
  metrics:[{metric:"input_tokens",quantity:"10",unitPrice:"0.000002"}]};
 await db.usage.record(row);
 eq(await db.usage.listAll(),[row]);
 const web={backend:"tavily",keyId:"k",action:"search",hour,requests:1};
 await db.webSearchUsage.record(web);
 eq(await db.webSearchUsage.listAll(),[web]);
 await db.performance.recordSample({hour,keyId:"k",model:"m",upstream:"u",operation:"chat",runtimeLocation:"HKG",ttftMs:150.5,tpotUs:4000,success:true});
 const [sample]=await db.performance.listAll();
 eq([sample.ttftSamplesOk,sample.ttftMsSum,sample.tpotUsSum,sample.buckets.length],[1,150.5,4000,2]);
 const q={actorUserId:1,isAdmin:true,visibleUserIds:[],visibleUpstreams:[],start:hour,end:"2026-07-13T00",
  filters:{keyIds:[],userIds:[],models:[],upstreams:[],operations:[],runtimeLocations:[]}};
 const overview=await db.performance.queryOverview({...q,groupBy:"model",bucketForHour:h=>h.slice(0,10)});
 eq(overview.series.map(r=>[r.bucket,r.group,r.requests]),[["2026-07-12","m",1]]);
 eq(overview.axes.none[0].requests,1);
 const state={upstreamId:"u",apiKeyId:"k",prefixHash:"p",responseId:"r",parentPrefixHash:null,expiresAt:100};
 await db.upstreamResponsesState.upsert(state);
 const match=await db.upstreamResponsesState.lookupLongestPrefix("u","k",["p"],99);
 eq([match.prefixHash,match.responseId,match.expiresAt],["p","r",100]);
 const snapshot={id:"r",apiKeyId:"k",itemIds:["x","y"],refreshedAt:86400000};
 await db.openaiResponsesSnapshots.insert(snapshot);
 eq(await db.openaiResponsesSnapshots.lookup("k","r",0),snapshot);
 const leases=db.scheduledMaintenance;
 eq(await leases.tryClaim("t",100,50),true);
 eq(await leases.tryClaim("x",101,50),false);
 await leases.release("t");
 `)
}
