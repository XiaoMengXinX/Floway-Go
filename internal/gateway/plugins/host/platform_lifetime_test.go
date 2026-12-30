package host

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestHostReleasesTimersAndSignals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := testRealm(t)
		refs, err := r.run(t.Context(), "evaluate", `(()=>{
 const arg={},callback=()=>timeout,timeout=setTimeout(callback,1,arg);
 const cleared=setTimeout(callback,500),immediate=setImmediate(callback);
 clearTimeout(cleared);
 const source=new AbortController().signal,any=AbortSignal.any([source]);
 const cycle={};cycle.self=cycle;
 return Object.entries({cycle,timeout,callback,arg,cleared,immediate,source,any})
  .map(([name,value])=>[name,new WeakRef(value)])
})()`)
		if err != nil {
			t.Fatal(err)
		}
		synctest.Sleep(2 * time.Millisecond)
		// Trigger QuickJS cycle collection in a later turn. The self-cycle is the control.
		got, err := r.run(t.Context(), "inspect", refs, `refs=>{
 for(let i=0;i<40000;i++){const a={};a.self=a}
 return refs.filter(([,ref])=>ref.deref()).map(([name])=>name).join()
}`)
		if err != nil || got != "" {
			t.Fatalf("still reachable = %v, err = %v", got, err)
		}
	})
}

func collectSignalCycles(t *testing.T, r *realm) {
	t.Helper()
	for range 2 {
		_, err := r.run(t.Context(), "inspect", nil, `()=>{for(let i=0;i<40000;i++){const a={};a.self=a}}`)
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestAbortSignalAnyLifetime(t *testing.T) {
	r := testRealm(t)
	state, err := r.run(t.Context(), "evaluate", `(()=>{
 const common=new AbortController(),refs=[];
 function run(){
  const source=new AbortController().signal,payload={};
  source.addEventListener("abort",()=>payload);
  const combo=AbortSignal.any([common.signal,source]);
  const single=new AbortController().signal;
  single.onabort=()=>single;
  const orphan=AbortSignal.any([new AbortController().signal]);
  orphan.onabort=()=>orphan;
  const cleared=AbortSignal.any([common.signal]),listener=()=>{};
  cleared.onabort=listener;
  cleared.addEventListener("abort",listener);
  cleared.onabort=null;
  cleared.removeEventListener("abort",listener);
  const once=AbortSignal.any([common.signal]),cancelled=AbortSignal.any([common.signal]);
  once.addEventListener("abort",listener,{once:true});
  once.dispatchEvent(new Event("abort"));
  const cancel=new AbortController();
  cancelled.addEventListener("abort",listener,{signal:cancel.signal});
  cancel.abort();
  const control={};control.self=control;
  for(const [key,value] of Object.entries({source,payload,combo,single,orphan,cleared,once,cancelled,control}))
   refs.push([key,new WeakRef(value)])
 }
 for(let i=0;i<32;i++)run();
 return {common,refs}
})()`)
	if err != nil {
		t.Fatal(err)
	}
	collectSignalCycles(t, r)
	got, err := r.run(t.Context(), "inspect", state, `({refs})=>{
 const counts={};
 for(const [key,ref] of refs)if(ref.deref())counts[key]=(counts[key]??0)+1;
 return JSON.stringify(counts)
}`)
	if err != nil || got != "{}" {
		t.Fatalf("still reachable = %v, err = %v", got, err)
	}
}

func TestAbortSignalAnyListeners(t *testing.T) {
	r := testRealm(t)
	state, err := r.run(t.Context(), "evaluate", `(()=>{
 const common=new AbortController(),events=[],reason={};
 const source=new AbortController().signal,first=AbortSignal.any([common.signal,source]);
 const second=AbortSignal.any([first,common.signal]),held=AbortSignal.any([second]);
 function record(name){
  return function(e){events.push(this===e.target&&this.reason===reason?name:"wrong target or reason")}
 }
 second.onabort=record("old");
 second.onabort=record("second");
 first.addEventListener("abort",record("first"),{once:true});
 return {common,events,reason,held,source:new WeakRef(source)}
})()`)
	if err != nil {
		t.Fatal(err)
	}
	collectSignalCycles(t, r)
	got, err := r.run(t.Context(), "inspect", state, `({common,events,reason,source,held})=>{
 if(source.deref())events.push("source retained");
 const nested=AbortSignal.any([held]);
 common.abort(reason);
 if(held.reason!==reason||nested.reason!==reason)events.push("wrong nested reason");
 return events.join()
}`)
	if err != nil || got != "first,second" {
		t.Fatalf("abort events = %v, err = %v", got, err)
	}
}

func TestAbortSignalAnyInvalidSource(t *testing.T) {
	got, err := testRealm(t).run(t.Context(), "inspect", nil, `()=>
 [{},{aborted:true},Object.create(AbortSignal.prototype)].map(value=>{
  try{AbortSignal.any([value])}catch(e){return e.name}
 }).join()`)
	if err != nil || got != "TypeError,TypeError,TypeError" {
		t.Fatalf("errors = %v, err = %v", got, err)
	}
}

func TestBufferByteLengthViews(t *testing.T) {
	got, err := testRealm(t).run(t.Context(), "inspect", nil, `()=>{
 const b=new ArrayBuffer(12);
 return [new Uint16Array(b,2,3),new DataView(b,1,4),new BigInt64Array(b,0,1)]
  .map(view=>Buffer.byteLength(view)).join()
}`)
	if err != nil || got != "6,4,8" {
		t.Fatalf("byte lengths = %v, err = %v", got, err)
	}
}
