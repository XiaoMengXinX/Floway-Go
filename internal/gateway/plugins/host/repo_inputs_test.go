package host

import "testing"

func TestRepoUserIDMatch(t *testing.T) {
	initRepoFixture(t)
	runRepoScript(t, `
 const {users}=api.getRepo();
 const user=await users.createNewUser({username:"sample",email:null,passwordHash:null,isAdmin:false,createdAt:"t",deletedAt:null});
 const id=user.id+0.5;
 const found=await users.getById(id);
 const deleted=await users.softDelete(id);
 eq(found,null);
 eq(deleted,false);
 eq(await users.getById(user.id),user);
 eq(await users.softDelete(user.id),true);
 eq(await users.getById(user.id),null);
 `)
}

func TestRepoGroupIDMatch(t *testing.T) {
	initRepoFixture(t)
	runRepoScript(t, `
 const {groups,users}=api.getRepo();
 const group=await groups.create("sample",10);
 const id=group.id+0.5;
 await users.save({id:0,username:"zero",createdAt:"t",isAdmin:false},[group.id]);
 await groups.setMember(group.id,0.5,false);
 eq(await groups.listMemberIds(group.id),[0]);
 eq(await groups.listMemberIds(id),[]);
 eq([...(await groups.listIdsByUserIds([0.5,0,0.5]))],[[0.5,[]],[0,[group.id]]]);
 eq(await groups.deleteMembershipsByUserId(0.5),0);
 eq(await groups.getById(id),null);
 eq(await groups.softDelete(id),false);
 eq(await groups.listIdsByUserId(0),[group.id]);
 `)
}

func TestRepoPrincipalIDMatch(t *testing.T) {
	initRepoFixture(t)
	runRepoScript(t, `
 const {accessRecords:r}=api.getRepo();
 const [record]=await r.list();
 const p={...record.principal,id:record.principal.id+0.5};
 eq(await r.listByPrincipal(p),[]);
 eq(await r.listByPrincipals([p,record.principal]),[record]);
 eq(await r.deleteByPrincipal(p),0);
 eq(await r.replace(record.id+0.5,record),null);
 eq(await r.replace(record.id+0.5,{...record,values:{}}).catch(e=>e.message),"Access record must set at least one permission");
 eq(await r.reorderModel("u",[record.id+0.5],[record.id]),null);
 eq(await r.delete(record.id+0.5),false);
 eq(await r.getById(record.id),record);
 `)
}

func TestRepoNestedIntegerWrites(t *testing.T) {
	initRepoFixture(t)
	runRepoScript(t, `
 const db=api.getRepo(),{groups,users}=db;
 const group=await groups.create("sample",10);
 const user=await users.getById(1);
 await users.save(user,[group.id]);
 const before=await db.readUserDirectory();
 for(const write of [
  ()=>groups.restore([{...group,name:"changed",memberIds:[user.id+0.5]}]),
  ()=>users.save({...user,id:0.5,username:"changed"}),
  ()=>db.restoreUsers({mode:"replace",users:[{...user,id:Number.MAX_SAFE_INTEGER+1}],externalIdentities:[],passkeys:[]})
 ]){
  let error;
  try{await write()}catch(e){error=e}
  eq(error instanceof RangeError,true);
  eq(await db.readUserDirectory(),before);
 }
 `)
}

func TestRepoAgentSetupIDMatch(t *testing.T) {
	initRepoFixture(t)
	runRepoScript(t, `
 const {agentSetup:s}=api.getRepo();
 const input={token:"example",userId:1,configurationJson:"{}",now:10,expiresAt:100};
 const record=await s.insertForUser(input);
 const change={...input,expectedRevision:1,configurationJson:'{"new":true}',expiresAt:200};
 eq(await s.updateConfiguration({...change,userId:1.5}),{status:"missing"});
 eq(await s.updateConfiguration({...change,expectedRevision:1.5}),{status:"revision-conflict",record});
 eq(await s.findByToken(input.token),record);
 `)
}

func TestRepoDisabledPublicModelIDs(t *testing.T) {
	initRepoFixture(t)
	runRepoScript(t, `
 const {upstreams:u}=api.getRepo();
 const upstream={id:"u",kind:"custom",name:"example",enabled:true,usageRefreshIntervalMinutes:5,sortOrder:2.5,
  createdAt:"a",updatedAt:"b",config:{},state:null,optionOverrides:{},disabledPublicModelIds:[" one ","","one","two"],proxyFallbackList:[],modelPrefix:null,hue:30};
 const invalid={...upstream,disabledPublicModelIds:["one",23]};
 async function check(call){
  let error;
  try{await call()}catch(e){error=e}
  eq(error?.message,"disabledPublicModelIds entries must be strings, got number")
 }
 await check(()=>u.insert({upstream:invalid}));
 eq(await u.listIds(),[]);
 await check(()=>u.insertAtEnd({upstream:invalid}));
 const previous=await u.insert({upstream});
 eq(previous.sortOrder,2.5);
 eq(previous.disabledPublicModelIds,["one","two"]);
 await check(()=>u.replace({previous,upstream:invalid}));
 eq(await u.replace({previous:{...previous,version:previous.version+0.5},upstream}),null);
 eq(await u.getById("u"),previous);
 `)
}

func TestRepoResponseCutoff(t *testing.T) {
	initRepoFixture(t)
	runRepoScript(t, `
 const s=api.getRepo().openaiResponsesSnapshots;
 const snapshot={id:"r",apiKeyId:"k",itemIds:[],refreshedAt:86400000};
 await s.insert(snapshot);
 eq(await s.lookup("k","r",86400000.5),null);
 eq(await s.lookup("k","r",86399999.5),snapshot);
 `)
}
