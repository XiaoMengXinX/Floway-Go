package host

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestPluginSQLChanges(t *testing.T) {
	runRepoScript(t, `
 let changes;
 const db=new api.SqlRepo({prepare(){return {bind(){return this},run(){return {meta:{changes}}}}}});
 const omitted="SQLite driver omitted meta.changes for ";
 const observed=[];
 for(const run of [
  ()=>db.plugins.deleteById("abc"),
  ()=>db.sessions.deleteExpired("t"),
  ()=>db.passkeys.deleteByUserId(1),
  ()=>db.passkeyChallenges.deleteExpired("t"),
  ()=>db.externalIdentities.releaseRemoved(1),
  ()=>db.upstreams.delete("u"),
  ()=>db.scheduledMaintenance.tryClaim("t",10,1)
 ])observed.push(await run().catch(e=>e.message));
 eq(observed,[omitted+"plugins.deleteById(abc)",omitted+"sessions.deleteExpired",
  omitted+"passkeys.deleteByUserId",omitted+"passkeyChallenges.deleteExpired",
  omitted+"externalIdentities.releaseRemoved",omitted+"upstreams.delete(u)",
  "Scheduled maintenance claim reported an invalid change count: undefined"]);
 eq(await db.sessions.deleteById("abc"),false);
 eq(await db.sessions.deleteByUserId(1),0);
 eq(await db.sessions.deleteByUserIdExcept(1,"abc"),0);
 changes=0;
 eq(await db.plugins.deleteById("abc"),false);
 eq(await db.sessions.deleteExpired("t"),0);
 changes=1;
 eq(await db.plugins.deleteById("abc"),true);
 `)
}

func TestPluginSQLBatch(t *testing.T) {
	runRepoScript(t, `
 const calls=[],failure=new Error("batch failed");
 const driver={
  prepare(sql){return {sql,bind(...args){return {sql,args,run(){calls.push("run");return {meta:{}}}}}}},
  exec(sql){calls.push(sql)},
  batch(statements){
   calls.push(statements.map(s=>s.sql.split(" ")[0]));
   eq(statements[1].args,[7,"g",2,"a",null]);
   eq(statements[2].args,[7,"[3]"]);
   return statements.map(()=>({meta:{}}))
  }
 };
 const db=new api.SqlRepo(driver);
 await db.groups.restore([{id:7,name:"g",hue:2,createdAt:"a",deletedAt:null,memberIds:[3]}]);
 eq(calls,[["UPDATE","INSERT","DELETE","INSERT"]]);
 driver.batch=statements=>{calls.push(statements.length);return []};
 await db.restoreUsers({mode:"merge",users:[],externalIdentities:[],passkeys:[]});
 eq(calls,[["UPDATE","INSERT","DELETE","INSERT"],0]);
 driver.batch=()=>{throw failure};
 eq(await db.restoreUsers({mode:"replace",users:[],externalIdentities:[],passkeys:[]}).catch(e=>e===failure),true);
 driver.batch=statements=>{
  eq(statements.map(s=>s.sql.split(" ")[2]),["users","external_identities","api_keys","group_members"]);
  return statements.map(()=>({meta:{}}))
 };
 eq(await db.externalIdentities.provisionUser({issuer:"i",subject:"s",username:"u",idTokenClaims:{},
  defaultKey:{id:"k",name:"n",key:"v",serverSecret:"s"},groupIds:[7],createdAt:"a"}),"created");
 driver.batch=()=>[{}, {meta:{changes:1}}];
 eq(await db.upstreams.publishModelsRefresh({id:"u",version:1,revision:2,fetchedAt:3,models:[]}).catch(e=>e.message),
  "SQLite driver omitted meta.changes for upstreams.publishModelsRefresh(u)");
 `)
}

func TestPluginSQLUsageChanges(t *testing.T) {
	runRepoScript(t, `
 const row={keyId:"k",model:"m",upstream:"u",hour:"2026-07-12T00",pricingSelector:{},requests:1,
  metrics:[{metric:"input_tokens",quantity:"10",unitPrice:null}]};
 const calls=[];
 let old,changes;
 const driver={prepare(sql){return {bind(){return this},
  run(){calls.push(sql.split(" ")[0]);return sql.includes("usage_requests")?{meta:{changes:1}}:{meta:{changes}}},
  all(){calls.push("SELECT");return {results:old?[{quantity:old}]:[]}}
 }}};
 const db=new api.SqlRepo(driver);
 const record=()=>db.usage.record(row).catch(e=>e.message);
 const missing="Invalid usage metric input_tokens change count: undefined";
 const result=await record();
 eq([result,calls],[missing,["INSERT","INSERT"]]);
 driver.batch=()=>[{meta:{changes:1}},{meta:{changes}}];
 eq(await record(),missing);
 changes=2;
 eq(await record(),"Invalid usage metric input_tokens change count: 2");
 changes=0.5;
 eq(await record(),"Invalid usage metric input_tokens change count: 0.5");
 driver.batch=()=>[{}, {meta:{changes:0}}];
 changes=undefined;
 eq(await record(),"SQL runtime did not report inserted usage row count");
 old="10";
 eq(await record(),"SQL runtime did not report updated usage row count");
 changes=1;
 eq(await record(),undefined);
 eq(calls,["INSERT","INSERT","SELECT","INSERT","SELECT","UPDATE","SELECT","UPDATE"]);
 old=undefined;
 eq(await db.usage.listAll(),[]);
 eq(calls.slice(8),["SELECT","SELECT"]);
 const failure=new Error("first write failed");
 delete driver.batch;
 driver.prepare=sql=>({run(){calls.push(sql);throw failure}});
 eq(await db.usage.deleteAll().catch(e=>e===failure),true);
 eq(calls.slice(10),["DELETE FROM usage"]);
 `)
}

func TestPluginSQLUsagePrepareBeforeWrite(t *testing.T) {
	runRepoScript(t, `
 const row={keyId:"k",model:"m",upstream:"u",hour:"2026-07-12T00",pricingSelector:{},requests:1,
  metrics:[{metric:"input_tokens",quantity:"10",unitPrice:null}]};
 const failure=new Error("insert failed");
 for(const stage of ["prepare","bind"]){
  let quantity="7";
  const writes=[];
  const db=new api.SqlRepo({prepare(sql){
   const insert=sql.startsWith("INSERT INTO usage(");
   if(insert&&stage==="prepare")throw failure;
   return {bind(){
    if(insert&&stage==="bind")throw failure;
    return {run(){
     writes.push(sql);
     if(sql.startsWith("DELETE"))quantity=null;
     return {meta:{changes:1}}
    }}
   }}
  }});
  eq(await db.usage.set(row).catch(e=>e===failure),true);
  eq([quantity,writes],["7",[]])
 }
 `)
}

func TestPluginSQLPairedReads(t *testing.T) {
	for _, method := range []string{"listCatalog", "listAll", "query"} {
		t.Run(method, func(t *testing.T) {
			runRepoScript(t, `
 const [method]=extra,seen=[];
 const identity={key_id:"k",model:"m",upstream:"u",hour:"2026-07-12T00",pricing_selector:"{}"};
 let release,timer;
 const ready=new Promise((resolve,reject)=>{
  release=resolve;
  timer=setTimeout(()=>reject(new Error("waiting for both queries: "+seen)),1000)
 });
 const db=new api.SqlRepo({prepare(sql){return {bind(){return this},async all(){
  seen.push(sql);
  if(seen.length===2)release();
  await ready;
  if(sql.includes("upstream_models"))return {results:[{upstream_id:"u",model_json:'{"id":"m","kind":"generation"}'}]};
  if(sql.includes("FROM upstreams"))return {results:[{id:"u",kind:"custom",name:"U",hue:30,
   model_prefix:null,model_prefix_addressable:null,model_prefix_listed:null}]};
  if(sql.includes("usage_requests"))return {results:[{...identity,requests:2}]};
  return {results:[{...identity,metric:"input_tokens",quantity:"10",unit_price:null}]}
 }}}});
 try{
  if(method==="listCatalog"){
   const catalog=await db.upstreamModels.listCatalog(null);
   eq(catalog.upstreams.map(u=>u.id),["u"]);
   eq(catalog.modelsByUpstream.get("u"),[{id:"m",kind:"generation"}])
  }else{
   const rows=method==="listAll"?await db.usage.listAll():await db.usage.query({keyIds:["k"],start:identity.hour,end:"2026-07-13T00"});
   eq(rows,[{keyId:"k",model:"m",upstream:"u",hour:identity.hour,pricingSelector:{},requests:2,
    metrics:[{metric:"input_tokens",quantity:"10",unitPrice:null}]}])
  }
  eq(seen.length,2)
 }finally{clearTimeout(timer)}
 `, method)
		})
	}
}

func TestPluginSQLPairedReadVersion(t *testing.T) {
	for _, method := range []string{"listCatalog", "listAll", "query"} {
		t.Run(method, func(t *testing.T) {
			runRepoScript(t, `
 const [method]=extra,seen=[];
 const identity={key_id:"k",model:"m",upstream:"u",hour:"2026-07-12T00",pricing_selector:"{}"};
 let version=1;
 const db=new api.SqlRepo({prepare(sql){return {bind(...args){
  eq(args,[identity.hour,"2026-07-13T00",'["k"]']);
  return this
 },all(){
  const table=sql.includes("upstream_models")?"upstream_models":sql.match(/FROM (\w+)/)[1];
  seen.push(table);
  if(seen.length===1)Promise.resolve().then(()=>{version=2});
  if(table==="upstreams")return {results:[{id:"u",kind:"custom",name:"U"+version,hue:30,
   model_prefix:null,model_prefix_addressable:null,model_prefix_listed:null}]};
  if(table==="upstream_models")return {results:[{upstream_id:"u",model_json:JSON.stringify({id:"m"+version,kind:"generation"})}]};
  if(table==="usage_requests")return {results:[{...identity,requests:version}]};
  return {results:version===1?[]:[{...identity,metric:"input_tokens",quantity:"10",unit_price:null}]}
 }}}});
 if(method==="listCatalog"){
  const catalog=await db.upstreamModels.listCatalog(null);
  eq([catalog.upstreams[0].name,catalog.modelsByUpstream.get("u")[0].id],["U1","m1"]);
  eq(seen,["upstreams","upstream_models"])
 }else{
  const rows=method==="listAll"?await db.usage.listAll():await db.usage.query({keyIds:["k"],start:identity.hour,end:"2026-07-13T00"});
  eq(rows,[{keyId:"k",model:"m",upstream:"u",hour:identity.hour,pricingSelector:{},requests:1,metrics:[]}]);
  eq(seen,["usage","usage_requests"])
 }
 `, method)
		})
	}
}

func TestPluginSQLPairedReadNestedQuery(t *testing.T) {
	runRepoScript(t, `
 const seen=[];
 const inner=new api.SqlRepo({prepare(sql){return {all(){
  seen.push(sql);
  return {results:[]}
 }}}});
 const outer=new api.SqlRepo({prepare(sql){return {async all(){
  if(sql.includes("usage_requests"))await inner.upstreams.listIds();
  return {results:[]}
 }}}});
 eq(await outer.usage.listAll(),[]);
 eq(seen.length,1)
 `)
}

func TestPluginSQLPairedReadErrorOrder(t *testing.T) {
	runRepoScript(t, `
 for(const reject of [false,true]){
  const first=new Error("metrics"),second=new Error("requests"),seen=[];
  const db=new api.SqlRepo({prepare(sql){return {all(){
   const failure=sql.includes("usage_requests")?second:first;
   seen.push(failure.message);
   if(reject)return Promise.reject(failure);
   throw failure
  }}}});
  eq(await db.usage.listAll().catch(e=>e===first),true);
  eq(seen,reject?["metrics","requests"]:["metrics"])
 }
 `)
}

func TestPluginSQLPairedReadFailure(t *testing.T) {
	r := testRealm(t)
	fn, err := r.run(t.Context(), "evaluate", `(async h=>{
 const {SqlRepo}=h("@floway-dev/gateway-repo");
 const failure=new Error("second read failed");
 let calls=0;
 const db=new SqlRepo({prepare(){return {all(){
  if(++calls===1)return new Promise(()=>{});
  throw failure
 }}}});
 return db.usage.listAll().catch(e=>e===failure)
})`)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	caught, err := Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport)
	r.mu.Lock()
	pending := len(r.pending)
	r.mu.Unlock()
	if err != nil || caught != true || pending != 0 {
		t.Fatalf("caught original error: %v, pending: %d, error: %v", caught, pending, err)
	}
}

func TestPluginSQLBatchCancellation(t *testing.T) {
	r := testRealm(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	factory, err := r.run(ctx, "evaluate", "(start=>()=>new Promise(resolve=>start(resolve)))")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan any, 1)
	adapter, err := Call(ctx, &Function{factory.(*Reference)}, nil, func(resolve any) { started <- resolve })
	if err != nil {
		t.Fatal(err)
	}
	pool := sql.OpenDB(pluginSQL{})
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	store := repo.New(pool, repo.Options{})
	done := make(chan error, 1)
	go func() {
		done <- store.Groups.DeleteAll(context.WithValue(ctx, sqlAdapterKey{}, adapter))
	}()
	var resolve any
	select {
	case resolve = <-started:
	case err := <-done:
		t.Fatalf("batch did not start: %v", err)
	}
	cancel()
	select {
	case err := <-done:
		r.mu.Lock()
		pending := len(r.pending)
		r.mu.Unlock()
		if !errors.Is(err, context.Canceled) || pool.Stats().InUse != 0 || pending != 0 {
			t.Fatalf("cancel: %v, in use: %d, pending: %d", err, pool.Stats().InUse, pending)
		}
	case <-time.After(time.Second):
		t.Errorf("batch still pending after cancellation, in use: %d", pool.Stats().InUse)
		_, _ = Call(t.Context(), resolve, nil)
	}
}

func TestPluginSQLUsageOnce(t *testing.T) {
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE usage_requests(key_id,model,upstream,hour,pricing_selector,requests,UNIQUE(key_id,model,upstream,hour,pricing_selector));
 CREATE TABLE usage(key_id,model,upstream,hour,pricing_selector,metric,quantity TEXT,unit_price,UNIQUE(key_id,model,upstream,hour,pricing_selector,metric))`); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	fn, err := testRealm(t).run(ctx, "evaluate", `(async(h,exec)=>{
 const {SqlRepo}=h("@floway-dev/gateway-repo");
 const db=new SqlRepo({prepare(sql){return {bind(...args){return {
  run(){const changes=exec(sql,...args);return {meta:sql.startsWith("INSERT INTO usage(")?{}:{changes}}},
  all(){return {results:[{quantity:exec(sql,...args)}]}}
 }}}}});
 return db.usage.record({keyId:"k",model:"m",upstream:"u",hour:"2026-07-12T00",pricingSelector:{},requests:1,
  metrics:[{metric:"input_tokens",quantity:"10",unitPrice:null}]}).catch(e=>e.message)
})`)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport, callback(func(ctx context.Context, a []any) (any, error) {
		for i, v := range a {
			if n, ok := v.(jsonx.Number); ok {
				a[i] = n.Float64()
			}
		}
		q := a[0].(string)
		if strings.HasPrefix(q, "SELECT") {
			var quantity string
			err := db.QueryRowContext(ctx, q, a[1:]...).Scan(&quantity)
			return quantity, err
		}
		result, err := db.ExecContext(ctx, q, a[1:]...)
		if err != nil {
			return nil, err
		}
		return result.RowsAffected()
	}))
	if err != nil {
		t.Fatal(err)
	}
	var quantity string
	if err := db.QueryRow("SELECT quantity FROM usage").Scan(&quantity); err != nil {
		t.Fatal(err)
	}
	if msg != "Invalid usage metric input_tokens change count: undefined" || quantity != "10" {
		t.Fatalf("message=%v, stored quantity=%q", msg, quantity)
	}
}
