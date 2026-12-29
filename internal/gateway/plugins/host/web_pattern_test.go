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
