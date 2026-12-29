package host

import "testing"

func TestWebURLProperties(t *testing.T) {
	ctx := t.Context()
	fn, err := testRealm(t).run(ctx, "evaluate", `(()=>{
 const check=(ok,label)=>{if(!ok)throw new Error(label)};
 const url=new URL("https://a:8080/a?b#c"),params=url.searchParams;
 check(!Object.keys(url).length,"own properties");
 url.search="?q=hello world#x";
 check(url.href==="https://a:8080/a?q=hello%20world%23x#c"&&params.get("q")==="hello world#x","search");
 params.append("x","+");
 check(url.search==="?q=hello+world%23x&x=%2B","live params");
 url.host="EXAMPLE.ORG";url.port="99999";url.username="a:@";url.pathname="b/../what?#";
 check(url.href==="https://a%3A%40@example.org:8080/what%3F%23?q=hello+world%23x&x=%2B#c","components");
 url.href="http://b:80/?#";
 check(url.href==="http://b/?#"&&params===url.searchParams&&!params.size,"href");
 url.port="443";url.protocol="https";
 check(url.origin==="https://b","default port");
 check(new URL("file://host/a").origin==="null"&&new URL("blob:https://a/x").origin==="https://a","origin");
 for(const x of [params,new FormData(),new Headers()]){
  check(x.entries===x[Symbol.iterator],"iterator alias");
  const it=x.entries();
  check(Object.prototype.toString.call(it)==="[object "+x.constructor.name+" Iterator]","iterator tag");
  check(Object.getPrototypeOf(it)===Object.getPrototypeOf(x.keys()),"iterator prototype")
 }
})`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Call(ctx, &Function{fn.(*Reference)}, nil); err != nil {
		t.Fatal(err)
	}
}
