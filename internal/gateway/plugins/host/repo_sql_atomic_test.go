package host

import "testing"

func TestPluginSQLAtomicBatchCapture(t *testing.T) {
	runRepoScript(t, `
 const calls=[],writes=[];
 const driver={prepare(sql){return {sql,bind(){return this},run(){
  if(writes.length)throw Error("second write failed");
  writes.push(sql);
  return {meta:{changes:1}}
 }}}};
 const db=new api.SqlRepo(driver);
 const restore=mode=>db.restoreUsers({mode,users:[],externalIdentities:[],passkeys:[]});
 for(const [start,count,result] of [
  [()=>restore("replace"),5,undefined],
  [()=>restore("merge"),0,undefined],
  [()=>db.groups.restore([{id:7,name:"g",hue:2,createdAt:"a",deletedAt:null,memberIds:[]}]),4,undefined],
  [()=>db.externalIdentities.provisionUser({issuer:"i",subject:"s",username:"u",idTokenClaims:{},
    defaultKey:{id:"k",name:"n",key:"v",serverSecret:"s"},groupIds:[],createdAt:"a"}),3,"created"]
 ]){
  driver.batch=function(stmts){
   calls.push([this===driver,stmts.length]);
   return stmts.map(()=>({meta:{changes:1}}))
  };
  const pending=start();
  delete driver.batch;
  eq(await pending,result);
  eq({writes,calls},{writes:[],calls:[[true,count]]});
  calls.length=0
 }
 `)
}

func TestPluginSQLMaintenanceChanges(t *testing.T) {
	runRepoScript(t, `
 let changes;
 const db=new api.SqlRepo({prepare(){return {bind(){return this},run(){return {meta:{changes}}}}}});
 const lease=db.scheduledMaintenance;
 for(changes of [0.5,null,"1",false]){
  for(const [run,action] of [
   [()=>lease.tryClaim("x",1,0),"claim"],
   [()=>lease.renew("x",2),"renewal"],
   [()=>lease.release("x"),"release"]
  ])eq(await run().catch(e=>e.message),"Scheduled maintenance "+action+" reported an invalid change count: "+changes)
 }
 `)
}
