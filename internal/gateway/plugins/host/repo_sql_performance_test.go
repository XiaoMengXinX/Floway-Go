package host

import "testing"

func TestPluginSQLPerformanceStatements(t *testing.T) {
	runRepoScript(t, `
 const calls=[];
 let failure;
 const step=(op,sql,result)=>{
  calls.push([op,sql.split(" FROM ")[1].split(" ")[0]]);
  if(failure)throw failure;
  return result
 };
 const db=new api.SqlRepo({
  prepare(sql){return {bind(){return this},
   all:async()=>step("all",sql,{results:[]}),
   run:async()=>step("run",sql,{meta:{changes:1}})
  }},
  batch(){throw new Error("unexpected batch")}
 });
 eq(await db.performance.listAll(),[]);
 await db.performance.deleteAll();
 eq(calls,[["all","performance_summary"],["all","performance_buckets"],
  ["run","performance_buckets"],["run","performance_summary"]]);
 failure=new Error("statement failed");
 for(const [method,call] of [["listAll",["all","performance_summary"]],["deleteAll",["run","performance_buckets"]]]){
  calls.length=0;
  eq(await db.performance[method]().catch(e=>e===failure),true);
  eq(calls,[call])
 }
 `)
}
