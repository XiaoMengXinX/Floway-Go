package host

import "testing"

func TestWebURLPattern(t *testing.T) {
	r := testRealm(t)
	ctx := t.Context()
	fn, err := r.run(ctx, "evaluate", `(()=>{
 const check=(value,label)=>{if(!value)throw new Error(label)};
 const baseURL="https://u:p@example.org:8443/a/b?x#h";
 const pattern=new URLPattern({baseURL,pathname:"items/:id"});
 check(Object.prototype.toString.call(pattern)==="[object URLPattern]","tag");
 check(!Object.keys(pattern).length,"own properties");
 for(const [key,value] of Object.entries({protocol:"https",username:"*",password:"*",hostname:"example.org",port:"8443",pathname:"/a/items/:id",search:"*",hash:"*",hasRegExpGroups:false})){
  const d=Object.getOwnPropertyDescriptor(URLPattern.prototype,key);
  check(d.enumerable&&!d.configurable&&d.get&&!d.set&&!Reflect.set(pattern,key,"changed")&&pattern[key]===value,key)
 }
 const match=pattern.exec("items/42?q#z",baseURL);
 check(match.inputs[1]===baseURL&&match.pathname.input==="/a/items/42"&&match.pathname.groups.id==="42"&&match.search.groups[0]==="q","exec");
 check(!pattern.test("http://example.org:8443/a/items/42"),"scheme");
 check(new URLPattern("../items/:id",baseURL).test("https://example.org:8443/items/42?q#z"),"relative");
 check(new URLPattern({baseURL}).test(baseURL),"base");
 check(new URLPattern("#other",baseURL).test("#other",baseURL),"hash");
 check(new URLPattern("?other",baseURL).test("?other#z",baseURL),"search");
 let reads=0;
 const encoded=new URLPattern({baseURL,get pathname(){reads++;return "%5C"}});
 check(reads===1&&encoded.pathname==="/a/%5C","encoded pathname");
 const host=new URLPattern({baseURL,hostname:"other.org"});
 check(host.protocol==="https"&&host.port==="*"&&host.pathname==="*","host");
 check(new URLPattern("https://:sub.example.org/:id").test("https://a-b.example.org/42?q#z"),"absolute");
 for(const args of [[{},baseURL],["/items"],[{baseURL:"bad"}]]){
  let error;
  try{new URLPattern(...args)}catch(e){error=e}
  check(error instanceof TypeError,"invalid input")
 }
})`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Call(ctx, &Function{fn.(*Reference)}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestURLPatternMatches(t *testing.T) {
	ctx := t.Context()
	got, err := testRealm(t).run(ctx, "inspect", nil, `()=>{
 const match=(pathname,url)=>new URLPattern({pathname}).test(url);
 const secure=new URLPattern("wss://e.com:443/a");
 if(!secure.test("wss://e.com/a")||!new URLPattern({protocol:"wss",port:"443"}).test("wss://e.com/"))throw Error("wss port");
 const key=new URLPattern({pathname:"/:__proto__",port:8080});
 let reads=0;
 const input={get pathname(){return ++reads===1?"/ok":"/wrong"}};
 if(key.port!=="*"||key.exec(input).pathname.groups.__proto__!=="ok"||reads!==1)throw Error("dictionary capture");
 reads=0;
 if(!key.test(input)||reads!==1)throw Error("test dictionary");
 const parts=new URLPattern({pathname:"/files/:name.:ext"}).exec("https://a.test/files/a.b.txt").pathname.groups;
 let duplicate;
 try{new URLPattern({pathname:"/:id/:id"})}catch(e){duplicate=e.name}
 return JSON.stringify([
  match("/items/:id?","https://x/items"),match("/item/:id([0-9]+)","https://x/item/42"),
  match("/item/:id([0-9]+)","https://x/item/no"),match("/users/:id",{pathname:"/users/42"}),
  match("/中文","https://a.test/中文"),new URLPattern({hostname:":sub.EXAMPLE.COM"}).test("https://a.example.com/"),
  parts.name,parts.ext,duplicate
 ])
}`)
	if err != nil {
		t.Fatal(err)
	}
	if got != `[true,true,false,true,true,true,"a","b.txt","TypeError"]` {
		t.Fatal(got)
	}
}

func TestURLSearchParamsPairs(t *testing.T) {
	ctx := t.Context()
	got, err := testRealm(t).run(ctx, "inspect", nil, `()=>{
 const pair=Object.assign(()=>{},{*[Symbol.iterator](){yield "k";yield "v"}});
 if(String(new URLSearchParams([pair]))!=="k=v")throw Error("iterable pair");
 const params=new URLSearchParams([new Set(["key","value"]),["key",undefined]]);
 const code=f=>{try{f()}catch(e){return e.code}};
 for(const pair of [["role","a","b"],["key"],"ab",null]){
  if(code(()=>new URLSearchParams([pair]))!=="ERR_INVALID_TUPLE")throw Error("accepted tuple: "+pair)
 }
 for(const k of ["append","set","get","has","getAll","delete"]){
  if(code(()=>params[k]())!=="ERR_MISSING_ARGS")throw Error("missing key: "+k)
 }
 if(code(()=>params.append("x"))!=="ERR_MISSING_ARGS")throw Error("missing value");
 return String(params)
}`)
	if err != nil {
		t.Fatal(err)
	}
	if got != "key=value&key=undefined" {
		t.Fatal(got)
	}
}

func TestURLSearchParamsLifetime(t *testing.T) {
	r := testRealm(t)
	ctx := t.Context()
	state, err := r.run(ctx, "evaluate", `(()=>{
 const url=new URL("https://x.test/?a=1"),params=url.searchParams;
 const held=new URL("https://x.test/?q=1");
 held.search="?q=2";
 return {url:new WeakRef(url),params:new WeakRef(params),held,live:held.searchParams}
})()`)
	if err != nil {
		t.Fatal(err)
	}
	collectHostCycles(t, r)
	got, err := r.run(ctx, "inspect", state, `({url,params,held,live})=>{
 if(url.deref()||params.deref())throw Error("unreferenced URL and params retained");
 if(live.get("q")!=="2")throw Error("initial query");
 held.href="https://x.test/?a=b";
 live.set("x","a b");
 return live===held.searchParams&&held.search==="?a=b&x=a+b"
}`)
	if err != nil || got != true {
		t.Fatalf("live search params: %v, %v", got, err)
	}
}
