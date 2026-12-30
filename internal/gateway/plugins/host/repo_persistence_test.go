package host

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
)

func TestRouteRepoIdentity(t *testing.T) {
	other := initRepoFixture(t)
	current := initRepoFixture(t)
	ctx := t.Context()
	if _, err := other.Groups.Create(ctx, "other", 23); err != nil {
		t.Fatal(err)
	}
	fn, err := testRealm(t).run(ctx, "evaluate", `(h=>{
 const {getRepo,SqlRepo}=h("@floway-dev/gateway-repo");
 const {gatewayRuntimeBindingsFromContext:bindings}=h("@floway-dev/gateway-runtime");
 const {Hono}=h("hono"), seen=new Map();
 return new Hono().onError((e,c)=>c.text(e.message,500)).get("/:name",async c=>{
  const name=c.req.param("name"), db=bindings(c).repo;
  if(!(db instanceof SqlRepo)||db!==c.env.bindings.repo||db!==bindings(c).repo)throw new Error("request identity");
  if((db===getRepo())!==(name==="current"))throw new Error("global identity");
  if(seen.has(name)&&seen.get(name)!==db)throw new Error("repeated request");
  seen.set(name,db);
  return c.json([(await db.readUserDirectory()).groups.map(g=>g.name),await db.upstreams.listIds()])
 })
})`)
	if err != nil {
		t.Fatal(err)
	}
	app, err := Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport)
	if err != nil {
		t.Fatal(err)
	}
	routes := &Routes{Reference: app.(*Reference)}
	for _, tc := range []struct {
		db         *repo.Repo
		name, want string
	}{
		{current, "current", `[[],[]]`},
		{other, "other", `[["other"],[]]`},
		{current, "current", `[[],[]]`},
		{other, "other", `[["other"],[]]`},
	} {
		req := httptest.NewRequestWithContext(WithBindings(ctx, &gw.Bindings{Repo: tc.db}), "GET", "/"+tc.name, nil)
		w := httptest.NewRecorder()
		routes.ServeHTTP(w, req)
		if w.Code != 200 || w.Body.String() != tc.want {
			t.Fatalf("%s: %d %s", tc.name, w.Code, w.Body.String())
		}
	}
}

func TestRepoStoredJSONWrites(t *testing.T) {
	initRepoFixture(t)
	runRepoScript(t, `
 const u=api.getRepo().upstreams;
 const nested=new Set([9,10,1]), config={nested}, state={items:[{nested}]};
 const upstream={id:"u",kind:"custom",name:"sample",enabled:true,sortOrder:0,createdAt:"a",updatedAt:"a",
  config,state,optionOverrides:{},disabledPublicModelIds:[],proxyFallbackList:[],modelPrefix:null,hue:30};
 const expectedConfig=JSON.parse(api.serializeStoredConfig(config)),expectedState=JSON.parse(api.serializeStoredState(state));
 for(const method of ["insert","insertAtEnd"]){
  const row=await u[method]({upstream:{...upstream,id:method}});
  eq([row.config,row.state],[expectedConfig,expectedState])
 }
 const original=await u.insert({upstream});
 await u.saveState("u",()=>({nested}));
 const saved=await u.getById("u");
 eq(saved.state,{nested:[1,10,9]});
 const replaced=await u.replace({previous:{...original,state},upstream:{...upstream,config:{next:nested}}});
 eq([replaced.config,replaced.state],[{next:[1,10,9]},saved.state]);
 const changed=await u.replace({previous:replaced,upstream});
 eq(changed.state,expectedState);
 eq(state.items[0].nested===nested&&nested instanceof Set,true);
 `)
}

func TestRepoSaveStateMutator(t *testing.T) {
	initRepoFixture(t)
	runRepoScript(t, `
 const u=api.getRepo().upstreams;
 await u.insert({upstream:{id:"u",kind:"custom",name:"sample",enabled:true,sortOrder:0,createdAt:"a",updatedAt:"a",
  config:{},state:null,optionOverrides:{},disabledPublicModelIds:[],proxyFallbackList:[],modelPrefix:null,hue:30}});
 `)
	t.Run("getter", func(t *testing.T) {
		runRepoScript(t, `
 const u=api.getRepo().upstreams;
 let n=0;
 await u.saveState("u",()=>({get a(){return ++n}}));
 eq([(await u.getById("u")).state,n],[{a:1},1]);
 n=0;
 await u.saveState("u",()=>({get z(){return ++n},get a(){return ++n}}));
 eq([(await u.getById("u")).state,n],[{a:1,z:2},2]);
 `)
	})
	t.Run("promise", func(t *testing.T) {
		runRepoScript(t, `
 const u=api.getRepo().upstreams;
 await u.saveState("u",async()=>({a:1}));
 eq((await u.getById("u")).state,{});
 `)
	})
}

func TestRepoStoredJSONRetry(t *testing.T) {
	store := initRepoFixture(t)
	runRepoScript(t, `
 const u=api.getRepo().upstreams;
 const row=await u.insert({upstream:{id:"u",kind:"custom",name:"sample",enabled:true,sortOrder:0,createdAt:"a",updatedAt:"a",
  config:{},state:null,optionOverrides:{},disabledPublicModelIds:[],proxyFallbackList:[],modelPrefix:null,hue:30}});
 const [writeWinner]=extra;
 const calls=[];
 await u.saveState("u",(state,version)=>{
  calls.push([state,version]);
  if(calls.length===1)writeWinner();
  return {...state,nested:new Set([9,10,calls.length])}
 });
 eq(calls,[[null,row.version],[{winner:true},row.version]]);
 eq((await u.getById("u")).state,{nested:[10,2,9],winner:true});
 const failure=new Error("mutator failed");
 let caught;
 try{await u.saveState("u",()=>{throw failure})}catch(e){caught=e}
 eq(caught===failure,true);
 `, callback(func(ctx context.Context, _ []any) (any, error) {
		return nil, store.Upstreams.SaveState(ctx, "u", func(any, int64) (any, error) {
			return object("winner", true), nil
		})
	}))
}
