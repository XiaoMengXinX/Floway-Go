package host

import "testing"

func TestPlatformBinaryAndTiming(t *testing.T) {
	for _, tc := range []struct{ name, script string }{
		{"views", `
 const b=Buffer.allocUnsafeSlow(6),v=b.subarray(2,5);
 v.set([0,10,255]);
 check(v.parent===b.buffer&&v.offset===2&&v.offset===v.byteOffset,"view");
 check(v.inspect()==="<Buffer 00 0a ff>"&&Buffer.alloc(0).inspect()==="<Buffer >","inspect");
 check(v.inspect===v[Symbol.for("nodejs.util.inspect.custom")],"custom");
 check(v.toLocaleString("hex")==="000aff","locale");
 for(const n of [51,52])check(Buffer.alloc(n,255).inspect()==="<Buffer "+"ff ".repeat(50)+"... "+(n-50)+" more byte"+(n===51?"":"s")+">","limit")`},
		{"codecs", `
 for(const [enc,input,n,hex,output] of [
  ["ascii","é",1,"2ee92e2e2e","i"],["latin1","Āÿ",2,"2e00ff2e2e","\0ÿ"],
  ["utf8","你好",3,"2ee4bda02e","你"],["ucs2","AB",2,"2e41002e2e","A"],
  ["hex","4142",2,"2e41422e2e","4142"],["base64","+/8=",2,"2efbff2e2e","+/8="],
  ["base64url","-_8",2,"2efbff2e2e","-_8"]]){
  const b=Buffer.alloc(5,46);
  check(b[enc+"Write"](input,1,3)===n&&b.toString("hex")===hex,enc+" write");
  check(b[enc+"Slice"](1,1+n)===output,enc+" slice")
 }`},
		{"borrowed", `
 const bytes=Uint8Array.of(97,98,97,98),p=Buffer.prototype;
 check(p.indexOf.call(bytes,"b")===1&&p.lastIndexOf.call(bytes,98)===3,"byte search");
 check(p.lastIndexOf.call(bytes,"ab")===2&&p.lastIndexOf.call(bytes,Uint8Array.of(97))===2,"reverse");
 for(const enc of ["utf8","latin1","ascii","hex","base64","base64url","ucs2"])
  check(p[enc+"Slice"].call(bytes,0,2)===Buffer.from("ab").toString(enc),enc+" slice");
 Object.setPrototypeOf(bytes,p);
 check(bytes.indexOf("b")===1&&bytes.lastIndexOf("b")===3,"prototype")`},
		{"lastIndexOf", `
 const b=Buffer.from("abaaba");
 check(b.lastIndexOf("a")===5&&b.lastIndexOf("aba",2)===0,"substring");
 check(b.lastIndexOf(97,-2)===3&&b.lastIndexOf(97,NaN)===5,"number");
 check(b.lastIndexOf(Uint8Array.of(97,98),-1)===3&&b.lastIndexOf("a",-9)===-1,"negative offset");
 check(b.lastIndexOf("")===6&&b.lastIndexOf("",-7)===0,"empty");
 check(b.lastIndexOf("6162","hex")===3&&Buffer.alloc(12).fill("ab").lastIndexOf("a")===10,"encoding");
 const w=Buffer.from("a\0a\0a\0!");
 check(w.lastIndexOf("a",-3,"ucs2")===2&&w.lastIndexOf(Buffer.from("a\0"),-3,"ucs2")===4,"wide");
 check(w.lastIndexOf(Buffer.from("a\0"),Infinity,"ucs2")===4,"unbounded reverse");
 check(w.lastIndexOf(Buffer.from("a\0q"),"ucs2")===4&&w.lastIndexOf("a","ucs2")===4,"wide bytes")`},
		{"bounds", `
 const b=Buffer.alloc(3);
 check(b.latin1Write("abc",1)===2&&b.hexWrite("414243",1,9)===2&&b.hexSlice()==="004142","remaining");
 check(b.hexSlice(4)===""&&b.utf8Slice(2,1)==="","empty");
 for(const enc of ["ascii","latin1","utf8"]){
  expect(()=>b[enc+"Write"]("x",1,3),"ERR_BUFFER_OUT_OF_BOUNDS",'"length" is outside of buffer bounds');
  expect(()=>b[enc+"Write"]("x",-1),"ERR_BUFFER_OUT_OF_BOUNDS",'"offset" is outside of buffer bounds')
 }
 expect(()=>b.hexWrite("ff",-1),"ERR_OUT_OF_RANGE","Index out of range");
 expect(()=>b.hexSlice(0,4),"ERR_OUT_OF_RANGE","Index out of range")`},
		{"performance", `
 const p=performance,origin=p.timeOrigin;
 check(p.toJSON().timeOrigin===origin&&JSON.parse(JSON.stringify(p)).timeOrigin===origin,"origin");
 p.mark(1,{startTime:2});p.mark("1",{startTime:3});p.mark(null,{startTime:4});
 p.measure("1","1",7);p.clearResourceTimings("1");check(p.getEntries().length===4,"resources");
 p.clearMarks(1);check(p.getEntriesByName("1").length===1&&p.getEntriesByName("null").length===1,"marks");
 p.clearMeasures(1);check(p.getEntries().length===1,"measures");
 for(const k of ["mark","clearMarks"])expect(()=>p[k]("nodeStart"),"ERR_INVALID_ARG_VALUE","The argument 'name' is invalid. Received 'nodeStart'");
 expect(()=>p.mark("x",[]),"ERR_INVALID_ARG_TYPE",'The "options" argument must be of type object. Received an instance of Array');
 for(const f of [p.mark,p.clearMarks,p.clearMeasures,p.clearResourceTimings,p.toJSON,p.now])
  expect(()=>f("x"),"ERR_INVALID_THIS",'Value of "this" must be of type Performance')`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := testRealm(t).run(t.Context(), "inspect", nil, `() => {
 function check(ok,label){if(!ok)throw Error(label)}
 function expect(fn,code,message){
  let error;try{fn()}catch(e){error=e}
  check(error?.code===code&&error.message===message,code+" got "+error)
 }
`+tc.script+`}`)
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
