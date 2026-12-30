package host

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestNodePlatform(t *testing.T) {
	r := testRealm(t)
	for _, tc := range []struct{ name, script, want string }{
		{"callbacks", `()=>[setTimeout,setInterval,setImmediate,queueMicrotask,process.nextTick].map(f=>{
 try{const h=f(1);clearTimeout(h)}catch(e){return e instanceof TypeError&&e.code}
}).join()`, "ERR_INVALID_ARG_TYPE,ERR_INVALID_ARG_TYPE,ERR_INVALID_ARG_TYPE,ERR_INVALID_ARG_TYPE,ERR_INVALID_ARG_TYPE"},
		{"handles", `()=>[setTimeout,setInterval,setImmediate].map(f=>{
 const h=f(()=>{},10000);
 try{return h.hasRef()&&h.unref()===h&&!h.hasRef()&&h.ref()===h&&h.hasRef()&&typeof h.refresh}
 finally{if(f===setImmediate)clearImmediate(h);else clearTimeout(h)}
}).join()`, "function,function,undefined"},
		{"decode", `()=>[["7b4","hex"],["333!24","hex"],["AA-f","base64"],["AB==q","base64url"],
 ["e","base64"],["yQ@=","base64"],["YQbca","base64"]].map(a=>Buffer.from(...a).toString("hex")).join()`, "7b,33,000f9f,00,,c9,6106dc"},
		{"encoded length", `()=>[Buffer.byteLength("ffzz","hex"),Buffer.byteLength("YQ==abc","base64"),Buffer.byteLength("YQ==","base64url")].join()`, "2,5,1"},
		{"utf16", `()=>{const b=Buffer.from("a💧","ucs-2");return [b.toString("hex"),b.indexOf("💧","utf16le"),b.toString("utf-16le")].join()}`, "61003dd8a7dc,2,a💧"},
		{"fill", `()=>[Buffer.alloc(3,"ab"),Buffer.alloc(5,"ff01","hex"),Buffer.alloc(3,new Uint8Array([2,3]))].map(b=>b.toString("hex")).join()`, "616261,ff01ff01ff,020302"},
		{"encodings", `()=>["Utf-8","uCs-2","utf16le","base64url","binary","hex","utf16-le","",null].map(Buffer.isEncoding).join()`, "true,true,true,true,true,true,false,false,false"},
		{"allocation", `()=>{const b=Buffer.allocUnsafe(4);return [Buffer.isBuffer(b),b.length].join()}`, "true,4"},
		{"comparison", `()=>{const a=Buffer.from("abc"),b=new Uint8Array([97,98,99,1]);
 return [a.equals(b.subarray(0,3)),a.compare(b),a.compare(b,1,3,1),Buffer.compare(b,a),a.equals(b)].join()}`, "true,-1,0,1,false"},
		{"read", `()=>{const b=Buffer.from([255,1]);let code;
 try{b.readUInt8(2)}catch(e){code=e.code}
 return [b.readUInt8(),b.readUInt8(1),code].join()}`, "255,1,ERR_OUT_OF_RANGE"},
		{"search", `()=>{const a=Buffer.from("abcabc");return [a.indexOf("c"),a.indexOf(98,-3),a.indexOf("6263",2,"hex"),
 a.indexOf(Buffer.from("ca")),a.indexOf(new Uint8Array([99,100])),a.indexOf("",10),a.indexOf("b","utf8")].join()}`, "2,4,4,2,-1,6,1"},
		{"env", `()=>{const env=process.env;env.FLOWAY_SYNTHETIC_TEST=17;
 const result=[Object.keys(env).includes("FLOWAY_SYNTHETIC_TEST"),env.FLOWAY_SYNTHETIC_TEST==="17"];
 delete env.FLOWAY_SYNTHETIC_TEST;return result.join()}`, "true,true"},
		{"events", `()=>{const calls=[],key=Symbol(),listener=function(v){calls.push(this===process,v)};
 const result=[process.on(key,listener)===process,process.emit(key,42),process.off(key,listener)===process,process.emit(key,7)];
 return result.concat(calls).join()}`, "true,true,true,false,true,42"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := r.run(t.Context(), "inspect", nil, tc.script)
			if err != nil || got != tc.want {
				t.Fatalf("got %v, err %v, want %s", got, err, tc.want)
			}
		})
	}
}

func TestNodePlatformTickOrder(t *testing.T) {
	r := testRealm(t)
	calls, err := r.run(t.Context(), "evaluate", `(()=>{
 const calls=[];
 process.nextTick(()=>calls.push("tick"));
 queueMicrotask(()=>calls.push("micro"));
 Promise.resolve().then(()=>calls.push("then"));
 return calls
})()`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.run(t.Context(), "inspect", calls, "calls=>calls.join()")
	if err != nil || got != "micro,then,tick" {
		t.Fatalf("ESM order = %v, err = %v", got, err)
	}
}

func TestNodePlatformTimer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := testRealm(t)
		state, err := r.run(t.Context(), "evaluate", `(()=>{
 const calls=[],start=process.hrtime(),ns=process.hrtime.bigint(),up=process.uptime();
 const h=setTimeout(function(arg){
  calls.push(this===h&&arg);
  queueMicrotask(()=>calls.push("micro"));process.nextTick(()=>calls.push("tick"))
 },10,"timer").unref();
 const cancelled=setTimeout(()=>calls.push("cancelled"),10);clearTimeout(cancelled);cancelled.refresh();
 const numeric=setTimeout(()=>calls.push("numeric"),10),id=+numeric;numeric.refresh();clearTimeout(id);
 setTimeout(()=>calls.push("overflow"),2**31);
 setTimeout(()=>calls.push(h.refresh()===h&&!h.hasRef()),6);
 return {calls,h,start,ns,up}
})()`)
		if err != nil {
			t.Fatal(err)
		}
		check := func(expr, want string) {
			t.Helper()
			got, err := r.run(t.Context(), "inspect", state, expr)
			if err != nil || got != want {
				t.Fatalf("got %v, err %v, want %s", got, err, want)
			}
		}
		synctest.Sleep(11 * time.Millisecond)
		check(`s=>s.calls.join()`, "overflow,true")
		synctest.Sleep(5 * time.Millisecond)
		check(`s=>{s.h.refresh();return s.calls.join()}`, "overflow,true,timer,tick,micro")
		synctest.Sleep(10 * time.Millisecond)
		check(`s=>s.calls.join()`, "overflow,true,timer,tick,micro,timer,tick,micro")
		check(`s=>[...process.hrtime(s.start),process.hrtime.bigint()-s.ns,process.uptime()-s.up].join()`, "0,26000000,26000000,0.026")
	})
}
