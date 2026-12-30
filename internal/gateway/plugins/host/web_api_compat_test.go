package host

import "testing"

func TestWebAPICompatibility(t *testing.T) {
	r := testRealm(t)
	for _, tc := range []struct{ name, body string }{
		{"abortCleanup", `
 const c=new AbortController(),reason={},events=[],failure=new Error("listener");
 const report=(e,origin)=>events.push(e===failure?origin:"wrong error");
 c.signal.addEventListener("abort",()=>{events.push("throw");throw failure});
 c.signal.onabort=()=>events.push("cleanup");
 process.on("uncaughtException",report);
 try{
  c.abort(reason);
  check(events.join()==="throw,cleanup"&&c.signal.reason===reason,"abort cleanup");
  await new Promise(resolve=>process.nextTick(resolve));
  check(events.join()==="throw,cleanup,uncaughtException","async report")
 }finally{process.off("uncaughtException",report)}`},
		{"abortOrder", `
 const c=new AbortController(),other=new AbortController(),events=[],reason={};
 const any=AbortSignal.any([c.signal,other.signal]),nested=AbortSignal.any([any]);
 any.onabort=()=>events.push("any");
 nested.onabort=()=>events.push("nested");
 c.signal.onabort=()=>{
  other.abort("later");
  events.push(any.reason===reason&&nested.reason===reason?"source":"pending")
 };
 const req=new Request(url,{signal:c.signal});
 req.signal.onabort=()=>events.push("request");
 c.abort(reason);
 check(events.join()==="source,request,any,nested",events.join());
 check(AbortSignal.any([c.signal]).reason===reason,"already aborted")`},
		{"dispatch", `
 const t=new EventTarget(),events=[];
 t.addEventListener("go",()=>{events.push("first");t.addEventListener("go",()=>events.push("added"))},{once:true});
 t.dispatchEvent(new Event("go"));
 check(events.join()==="first","added during dispatch");
 t.dispatchEvent(new Event("go"));
 check(events.join()==="first,added","next dispatch");
 t.addEventListener("two",()=>{events.push("a");t.addEventListener("two",()=>events.push("c"))});
 t.addEventListener("two",()=>events.push("b"));
 t.dispatchEvent(new Event("two"));
 check(events.slice(2).join()==="a,b,c","addition before the last listener")`},
		{"exception", `
 const cause={},ex=new DOMException("bad",{name:"AbortError",cause});
 check(ex.name==="AbortError"&&ex.code===20&&ex.message==="bad","name");
 check(ex.cause===cause&&!Object.keys(ex).includes("cause"),"cause");
 check(new DOMException("",{}).name==="undefined","missing name")`},
		{"methods", `
 for(const method of ["get","hEad","put","PoST","delete","options"])
  check(new Request(url,{method}).method===method.toUpperCase(),method);
 for(const method of ["patch","pAtCH","x-Custom"])
  check(new Request(url,{method}).clone().method===method,method)`},
		{"requestValidation", `
 for(const method of ["bad name","","x/"])
  throws(()=>new Request(url,{method}),"TypeError: '"+method+"' is not a valid HTTP method.");
 for(const method of ["TRACE","track","Connect"])
  throws(()=>new Request(url,{method}),"TypeError: '"+method+"' HTTP method is unsupported.");
 const input="https://u:p@example.test";
 throws(()=>new Request(input),"TypeError: Request cannot be constructed from a URL that includes credentials: "+input)`},
		{"responseIterator", `
 let closed=false;
 async function* chunks(){try{yield Uint8Array.of(65);yield "文"}finally{closed=true}}
 const res=new Response(chunks());
 check(!res.headers.has("content-type")&&await res.text()==="A文"&&closed,"iterator body");
 closed=false;
 const reader=new Response(chunks()).body.getReader();
 await reader.read();await reader.cancel();
 check(closed,"iterator cancellation");
 throws(()=>new Request(url,{method:"POST",body:chunks()}),"TypeError: RequestInit: duplex option is required when sending a body.");
 const req=new Request(url,{method:"POST",body:chunks(),duplex:"half"});
 check(await req.text()==="A文","request iterator body");
 const bad=new Response((async function*(){yield 1})());
 const error=await bad.bytes().catch(e=>e);
 check(error instanceof TypeError&&error.code==="ERR_INVALID_ARG_TYPE","invalid iterator chunk")`},
		{"responseValidation", `
 throws(()=>Response.json(undefined),"TypeError: Value is not JSON serializable");
 throws(()=>Response.redirect(url,200),"RangeError: Invalid status code 200");
 for(const status of [301,302,303,307,308])check(Response.redirect(url,status).status===status,"redirect");
 for(const statusText of ["a\rb","a\n","\0","\x7f"])throws(()=>new Response(null,{statusText}),"TypeError: Invalid statusText");
 check(new Response(null,{statusText:"\té"}).statusText==="\té","status text")`},
		{"formData", `
 for(const [type,body] of [["APPLICATION/X-WWW-FORM-URLENCODED; charset=UTF-8","x=y"],
  ["Multipart/Form-Data; boundary=Ab","--Ab\r\nContent-Disposition: form-data; name=\"x\"\r\n\r\ny\r\n--Ab--\r\n"]]){
  const form=await new Response(body,{headers:{"Content-Type":type}}).formData();
  check(form.get("x")==="y",type)
 }`},
		{"headerPairs", `
 throws(()=>new Headers("xy"),"TypeError: Headers constructor: Argument 1 could not be converted to one of: sequence<sequence<ByteString>>, record<ByteString, ByteString>.");
 throws(()=>new Headers(["xy"]),'TypeError: Headers constructor: init[0] ("xy") is not iterable.');
 for(const pair of [[],["a"],["a","b","c"]])
  throws(()=>new Headers([pair]),"TypeError: Headers constructor: expected name/value pair to be length 2, found "+pair.length+".");
 check(new Headers([new Set(["X","y"])]).get("x")==="y","iterable pair")`},
		{"headerNames", `
 const h=new Headers({X:"y"});
 for(const op of ["get","has","delete"]){
  throws(()=>h[op](),"TypeError: Headers."+op+": 1 argument required, but 0 found.");
  throws(()=>h[op](Symbol()),"TypeError: Headers."+op+": name is a symbol, which cannot be converted to a ByteString.");
  throws(()=>h[op]("a b"),'TypeError: Headers.'+op+': "a b" is an invalid header name.');
  throws(()=>h[op]("中"),"TypeError: Cannot convert argument to a ByteString because the character at index 0 has a value of 20013 which is greater than 255.")
 }
 check(h.get("x")==="y","header value")`},
		{"paramsDecode", `
 const p=new URLSearchParams("x=%FF%41&y=%zz%2B+%20&z=%EF%BB%BF%FF");
 check(p.get("x")==="�A"&&p.get("y")==="%zz+  "&&p.get("z")==="\uFEFF�",p.toString())`},
		{"paramsCoercion", `
 check(String(new URLSearchParams(null))==="null="&&String(new URLSearchParams(42))==="42=","primitive");
 const p=new URLSearchParams("x=\ud800");
 p.append("\udc00","\ud800");
 check(p.get("x")==="�"&&p.has("\ud800","�"),"surrogate");
 p.set("\ud800","a");p.delete("\udc00","a");
 check(String(p)==="x=%EF%BF%BD","mutation")`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			fn, err := r.run(ctx, "evaluate", `(async()=>{
 const url="https://example.test/";
 const check=(ok,msg)=>{if(!ok)throw new Error(msg)};
 const throws=(f,want)=>{
  try{f()}catch(e){check(String(e)===want,String(e));return}
  throw new Error("expected "+want)
 };
`+tc.body+`})`)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Call(ctx, &Function{fn.(*Reference)}, nil); err != nil {
				t.Fatal(err)
			}
		})
	}
}
