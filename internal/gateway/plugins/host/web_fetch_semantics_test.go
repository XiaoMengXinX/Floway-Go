package host

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
)

func TestWebFetchSemantics(t *testing.T) {
	r := testRealm(t)
	for _, tc := range []struct{ name, script string }{
		{"cookie", `
 const headers=new Headers([["Cookie","a=1"],["cookie","b=2"],["Set-Cookie","x=1"],["set-cookie","y=2"]]);
 check(headers.get("COOKIE")==="a=1; b=2","cookie lookup");
 check(headers.get("Set-Cookie")==="x=1, y=2","set-cookie lookup");
 headers.append("Cookie","c=3");
 const copy=new Request(url,{headers}).clone().headers;
 check(copy.get("cookie")==="a=1; b=2; c=3","cookie iteration");
 check(copy.getSetCookie().join("|")==="x=1|y=2","set-cookie lines")`},
		{"requestInit", `
 const req=new Request(url,{method:"POST",body:"payload",headers:{x:"1"}});
 for(const [init,message] of [
  [{headers:null},"Headers constructor: Argument 1 could not be converted to one of: sequence<sequence<ByteString>>, record<ByteString, ByteString>."],
  [{priority:"HIGH"},"undefined: HIGH is not an accepted type. Expected one of high, low, auto."],
  [{window:false},"'window' option 'client' must be null"],
  [{signal:{}}],
  [{signal:{aborted:true}}],
  [{signal:{aborted:false,addEventListener(){},removeEventListener(){}}}]
 ]){
  throws(()=>new Request(req,init),message);
  check(!req.bodyUsed&&!req.body.locked,"failed init took the body")
 }
 for(const priority of ["high","low","auto"])new Request(url,{priority,window:null,signal:null});
 const moved=new Request(req,{headers:undefined,priority:"high"});
 check(req.bodyUsed&&moved.headers.get("x")==="1"&&await moved.text()==="payload","transfer")`},
		{"responseInit", `
 check(new Response(null,null).status===200,"null response init");
 const init=new Response("source",{status:202,statusText:"Accepted",headers:{"content-type":"application/example+json",x:"1"}});
 const result=Response.json({value:1},init);
 check(result.status===202&&result.statusText==="Accepted","inherited status");
 check(result.headers.get("content-type")==="application/example+json"&&(await result.json()).value===1,"JSON body");
 result.headers.set("x","2");
 check(init.headers.get("x")==="1"&&await init.text()==="source","independent init");
 const ignored={get url(){throw Error("url")},get redirected(){throw Error("redirected")}};
 for(const r of [new Response(null,ignored),Response.json({},ignored)])
  check(r.url===""&&!r.redirected&&r.type==="default","public metadata");
 const copy=Response.json({},Response.redirect(url));
 check(copy.status===302&&copy.headers.get("content-type")==="application/json","redirect init");
 copy.headers.delete("location")`},
		{"immutable", `
 const fetched=await fetch(url,{headers:[["Cookie","a=1"],["Cookie","b=2"]]});
 for(const original of [fetched,Response.redirect(url),Response.error()]){
  const copy=original.clone();
  check(copy.headers!==original.headers,"independent headers");
  for(const r of [original,copy]){
   for(const op of ["set","append","delete"])throws(()=>r.headers[op]("x","new"),"immutable");
   const h=new Headers(r.headers);
   h.set("x","mutable");
   if(original===fetched){
    check(r.type==="basic"&&r.url===url+"final"&&r.redirected,"fetch metadata");
    check(r.headers.get("x")==="original"&&await r.text()==="hello","fetch body")
   }else if(r.status===302)check(r.type==="default"&&r.headers.get("location")===url,"redirect");
   else check(r.type==="error"&&r.status===0,"error")
  }
 }
 const fresh=new Response("replacement",fetched);
 check(fresh.type==="default"&&fresh.url===""&&!fresh.redirected,"fresh response");
 fresh.headers.set("x","mutable");
 const copy=fresh.clone();
 copy.headers.delete("x");
 check(fresh.headers.get("x")==="mutable","mutable clone")`},
		{"urlEncodedBOM", `
 const headers={"Content-Type":"application/x-www-form-urlencoded"};
 for(const body of ["\uFEFFa=1&a=2&b=x+y","%EF%BB%BFa=1&a=2&b=x+y"]){
  for(const r of [new Request(url,{method:"POST",headers,body}),new Response(body,{headers})]){
   const data=await r.formData();
   check(data.get("\uFEFFa")==="1"&&data.get("a")==="2"&&data.get("b")==="x y","preserve leading BOM")
  }
 }
 check(await new Response("\uFEFFa=1").text()==="a=1","text decoder still consumes BOM")`},
		{"formData", `
 for(const r of [new Request(url,{method:"POST",body:"a=b"}),new Response("a=b"),new Response()]){
  const error=await r.formData().catch(e=>e);
  check(error instanceof TypeError&&error.message==='Content-Type was not one of "multipart/form-data" or "application/x-www-form-urlencoded".',"unsupported type");
  if(r.body)check(r.bodyUsed&&r.body.locked&&await r.text().catch(e=>e) instanceof TypeError,"consumed body");
  else check(!r.bodyUsed,"null body")
 }
 const failure=new Error("read failed");
 const bad=new Response(new ReadableStream({pull(c){c.error(failure)}}));
 check(await bad.formData().catch(e=>e)===failure,"stream error precedes type error")`},
		{"contentType", `
 for(const [types,want] of [
  [['Text/Plain ; Charset="UTF-8"; Format=Flowed; FORMAT=other'],"text/plain;charset=utf-8;format=flowed"],
  [['application/example; title="A; B,C"; empty=""; ignored; x=a/b'],'application/example;title="a; b,c";empty="";x="a/b"'],
  [['text/plain; title="a\\"b"'],'text/plain;title="a\\"b"'],
  [["text/plain;charset=UTF-8","text/plain; format=fixed"],"text/plain;format=fixed;charset=utf-8"],
  [["text/plain;charset=UTF-8","text/plain;charset=ascii"],"text/plain;charset=ascii"],
  [["text/plain;charset=UTF-8","application/json","bad","*/*"],"application/json"]
 ]){
  const headers=types.map(type=>["Content-Type",type]);
  for(const r of [new Request(url,{method:"POST",body:"x",headers}),new Response("x",{headers})]){
   const blob=await r.blob();
   check(blob.type===want,types+" => "+blob.type)
  }
 }`},
		{"formContentType", `
 const body='--B;1,2\r\nContent-Disposition: form-data; name="x"\r\n\r\nv\r\n--B;1,2--';
 for(const params of ['boundary="B;1,2"; broken','Boundary="B;1,2"; boundary=wrong']){
  const headers=[["Content-Type","text/plain"],["Content-Type","multipart/form-data; "+params]];
  check((await new Response(body,{headers}).formData()).get("x")==="v",params)
 }
 const bareQuote={"Content-Type":'multipart/form-data; x=a"b; boundary=B'};
 check((await new Response(body.replaceAll("B;1,2","B"),{headers:bareQuote}).formData()).get("x")==="v","bare quote before boundary")
 const simpleBody=body.replaceAll("B;1,2","B");
 for(const params of ["boundary =B","boundary= B","boundary=wrong; boundary=B"]){
  const headers={"Content-Type":"multipart/form-data; "+params};
  const error=await new Response(simpleBody,{headers}).formData().catch(e=>e);
  check(error instanceof TypeError&&error.message==="Failed to parse body as FormData.",params)
 }
 const headers=[["Content-Type","multipart/form-data; boundary=B"],["Content-Type","application/x-www-form-urlencoded"]];
 check((await new Response("x=v",{headers}).formData()).get("x")==="v","last form type")`},
		{"blob", `
 for(const type of ["bad","text/","/plain","bad name/foo","a/b/c","*/*","Text/Plain;charset=UTF-8"]){
  const headers={"content-type":type};
  for(const r of [new Request(url,{method:"POST",body:"x",headers}),new Response("x",{headers})]){
   const blob=await r.blob();
   check(blob.type===(type==="Text/Plain;charset=UTF-8"?"text/plain;charset=utf-8":"")&&await blob.text()==="x",type)
  }
 }`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			fetch := fetcher(func(_ context.Context, url string, init httpx.FetchInit) (*httpx.Response, error) {
				if len(init.Headers) != 1 || init.Headers[0].Name != "cookie" || init.Headers[0].Value != "a=1; b=2" {
					t.Errorf("request headers = %v", init.Headers)
				}
				return &httpx.Response{
					URL: url + "final", Redirected: true, Status: 200, StatusText: "OK",
					Headers: httpx.NewHeaders([]httpx.HeaderLine{{Name: "x", Value: "original"}}),
					Body:    io.NopCloser(strings.NewReader("hello")),
				}, nil
			})
			fn, err := r.run(ctx, "evaluate", `(async fetch=>{
 const url="https://example.test/",check=(ok,msg)=>{if(!ok)throw Error(msg)};
 function throws(fn,message){
  try{fn()}catch(e){if(e instanceof TypeError&&(message===undefined||e.message===message))return;throw e}
  throw Error("expected "+message)
 }
`+tc.script+`
})`)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Call(ctx, &Function{fn.(*Reference)}, nil, fetch); err != nil {
				t.Fatal(err)
			}
		})
	}
}
