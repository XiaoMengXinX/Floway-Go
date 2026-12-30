package host

import "testing"

func TestRepoClassUserWrites(t *testing.T) {
	initRepoFixture(t)
	runRepoScript(t, `
 const db=api.getRepo();
 class User {
  id=5;username="Delta";email="delta@example.test";passwordHash=null;
  isAdmin=true;createdAt="t";deletedAt=null
 }
 const user=new User();
 await db.restoreUsers({mode:"replace",users:[user],externalIdentities:[],passkeys:[]});
 eq(await db.users.list(),[user]);
 user.username="Echo";
 await db.users.save(user);
 eq(await db.users.getById(5),user);
 `)
}

func TestRepoClassUserGetterWrites(t *testing.T) {
	initRepoFixture(t)
	runRepoScript(t, `
 const db=api.getRepo(), {users}=db;
 const zero={id:0,username:"zero",email:null,passwordHash:null,isAdmin:false,createdAt:"t",deletedAt:null};
 await users.save(zero);
 class User {
  get id(){return 5}
  username="Delta";email=null;passwordHash=null;isAdmin=true;createdAt="a";deletedAt=null
 }
 const user=new User();
 const check=async()=>{
  eq(await users.getById(0),zero);
  eq(await users.getById(5),{id:5,...user});
 };
 await users.save(user);
 await check();
 user.username="Echo";
 await db.restoreUsers({mode:"merge",users:[user],externalIdentities:[],passkeys:[]});
 await check();
 class Restore {
  mode="merge";users=[user];externalIdentities=[];passkeys=[]
 }
 user.username="Foxtrot";
 await db.restoreUsers(new Restore());
 await check();
 `)
}

const repoClassModelFixture = `
 const {upstreams:u,upstreamModels:m}=api.getRepo();
 const upstream={id:"u",kind:"custom",name:"example",enabled:true,sortOrder:0,createdAt:"a",updatedAt:"b",
  config:{},state:null,optionOverrides:{},disabledPublicModelIds:[],proxyFallbackList:[],modelPrefix:null,hue:30};
 class Model {
  id="new";upstreamModelId="r2";kind="generation";limits={};endpoints={openaiChatCompletions:{}}
 }
 const names=new Set([9,10,1]);
 const data={items:[{names,omitted:undefined}]};
 const expected={items:[{names:[1,10,9]}]};
`

func TestRepoManualModelsInsertTypeError(t *testing.T) {
	initRepoFixture(t)
	runRepoScript(t, repoClassModelFixture+`
 for(const name of ["insert","insertAtEnd"]){
  for(const manualModels of [null,"bad"]){
   let error;
   try{await u[name]({upstream,manualModels})}catch(e){error=e}
   eq(error instanceof TypeError,true);
   eq(await u.listIds(),[]);
  }
 }
 `)
}

func TestRepoClassModelsWriteNestedSet(t *testing.T) {
	initRepoFixture(t)
	runRepoScript(t, repoClassModelFixture+`
 class ModelsWrite {
  models=[{source:"auto",model:{...new Model(),upstreamData:data}}];
  cacheAction={kind:"preserve"}
 }
 await u.insert({upstream,modelsWrite:new ModelsWrite()});
 eq((await m.listByUpstream("u")).map(e=>[e.model.id,e.model.upstreamData]),[["new",expected]]);
 eq([...names],[9,10,1]);
 `)
}

func TestRepoClassModelWrites(t *testing.T) {
	initRepoFixture(t)
	runRepoScript(t, repoClassModelFixture+`
 const old={...new Model(),id:"old"};
 const row=await u.insert({upstream,modelsWrite:{models:[{source:"auto",model:old}],cacheAction:{kind:"preserve"}}});
 const models=async()=> (await m.listByUpstream("u")).map(e=>e.model);
 eq((await models()).map(m=>m.id),["old"]);
 const publish=(version,model)=>u.publishModelsRefresh({id:"u",version,revision:46,fetchedAt:100,models:[{source:"auto",model}]});
 const model=new Model();
 const next=await publish(row.version,model);
 eq(next!==null&&next!==row.version,true);
 eq(await models(),[{endpoints:{openaiChatCompletions:{}},id:"new",kind:"generation",limits:{},upstreamModelId:"r2"}]);
 await publish(next,{...model,upstreamData:data});
 eq((await models())[0].upstreamData,expected);
 model.id="manual";
 model.upstreamData=data;
 const saved=await u.replace({previous:await u.getById("u"),upstream,manualModels:[model],
  modelsWrite:{models:[{source:"manual",model}],cacheAction:{kind:"preserve"}}});
 eq(saved!==null,true);
 const manual=await m.listManualModels("u");
 eq(manual.map(m=>[m.id,m.upstreamData]),[["manual",expected]]);
 eq(await models(),manual);
 eq(model.upstreamData.items[0].names===names,true);
 eq([...names],[9,10,1]);
 `)
}
