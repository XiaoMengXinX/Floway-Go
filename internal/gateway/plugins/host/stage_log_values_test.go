package host

import (
	"testing"

	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
)

func TestStageLogReferenceLifetime(t *testing.T) {
	ctx := t.Context()
	r := testRealm(t)
	fn, err := r.run(ctx, "evaluate", `(async h=>{`+loggingGraph+`
 const big=123456789123456789n,err=Error("field"),bytes=new Uint8Array([1]);
 const getter=Error("getter"),sink=Error("sink"),bad={get x(){throw getter}};
 const map=new Map(),u16=new Uint16Array([1]),fn=()=>1;
 const nested=[{bytes}],fields={big,err,bytes,nested,map,u16,fn},held=[],logs=[];
 const host=createHostScope({onLog(entry){
  logs.push(entry);
  if(entry.message==="throw")throw sink
 }});
 function write(log){
  // Count only strong Map entries for these inputs, independently of Go GC.
  const set=Map.prototype.set;
  Map.prototype.set=function(k,v){
   if(v===big||v===err||v===bytes||v===u16||v===map||v===fn)held.push([this,k]);
   return set.call(this,k,v)
  };
  try{
   for(let i=0;i<8;i++){
    try{log.info("getter",{...fields,bad});throw Error("expected getter failure")}catch(e){if(e!==getter)throw e}
   }
   // Fail JSON encoding after the bridge has allocated its private IDs.
   const packError=Error("pack");
   Array.prototype.toJSON=()=>{throw packError};
   try{log.info("pack",fields);throw Error("expected pack failure")}catch(e){if(e!==packError)throw e}
   finally{delete Array.prototype.toJSON}
   log.info("ok",fields);
   try{log.info("throw",fields);throw Error("expected sink failure")}catch(e){if(e!==sink)throw e}
  }finally{Map.prototype.set=set}
 }
 const call=host.run(graph,{},{});
 try{await call}finally{host.cancel(call);host.close()}
 return ()=>{
  if(logs.length!==2)throw Error("unexpected log count "+logs.length);
  for(const {fields:f} of logs){
   if(f.fn!==fn||f.map!==map||f.u16!==u16||f.big!==big||f.err!==err||f.bytes!==bytes||f.nested[0].bytes!==bytes)throw Error("field identity");
   if(f.nested===nested||f.nested[0]===nested[0])throw Error("shared containers")
  }
  return held.filter(([map,key])=>map.has(key)).length
 }
})`)
	if err != nil {
		t.Fatal(err)
	}
	check, err := Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Call(ctx, check, nil)
	if err != nil || got != num(0) {
		t.Fatalf("retained log references = %v, err = %v", got, err)
	}
}

func TestStageLogSecrets(t *testing.T) {
	ctx := t.Context()
	r := testRealm(t)
	const write = `
 function write(log){
  const cycle={};cycle.self=cycle;
  const hidden=secret({toJSON(){throw Error("touched")}});
  log.info("m",{big:secret(1n),cycle:secret(cycle),nested:[{hidden}]})
 }`
	t.Run("js", func(t *testing.T) {
		fn, err := r.run(ctx, "evaluate", `(async h=>{`+loggingGraph+write+`
 const logs=[],host=createHostScope({onLog:e=>logs.push(e)});
 const call=host.run(graph,{},{});
 try{await call}finally{host.cancel(call);host.close()}
 const {big,cycle,nested}=logs[0].fields;
 return [big,cycle,nested[0].hidden].every(v=>v==="[REDACTED]")
})`)
		if err != nil {
			t.Fatal(err)
		}
		got, err := Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport)
		if err != nil || got != true {
			t.Fatalf("redacted fields = %v, err = %v", got, err)
		}
	})
	t.Run("native", func(t *testing.T) {
		fn, err := r.run(ctx, "evaluate", `(h=>{`+loggingGraph+write+`return graph})`)
		if err != nil {
			t.Fatal(err)
		}
		graph, err := Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport)
		if err != nil {
			t.Fatal(err)
		}
		var fields p.Fields
		host := p.NewHost(ctx, p.HostOptions{OnLog: func(e p.LogEntry) { fields = e.Fields }})
		defer host.Close()
		call := host.Run(graph.(*p.Compiled), p.Record{}, nil)
		defer host.Cancel(call)
		if _, err := call.Wait(); err != nil {
			t.Fatal(err)
		}
		big, _ := fields.Get("big")
		cycle, _ := fields.Get("cycle")
		nested, _ := fields.Get("nested")
		if big != "[REDACTED]" || cycle != "[REDACTED]" || asObject(asArray(nested).At(0)).Field("hidden") != "[REDACTED]" {
			t.Error("expected redacted fields")
		}
	})
}
