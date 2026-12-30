package host

import "testing"

func TestRequestOptions(t *testing.T) {
	ctx := t.Context()
	fn, err := testRealm(t).run(ctx, "evaluate", `(async()=>{
 const url="https://example.test/";
 const check=(ok,name)=>{if(!ok)throw new Error(name)};
 const defaults={cache:"default",credentials:"same-origin",destination:"",integrity:"",
  isHistoryNavigation:false,isReloadNavigation:false,keepalive:false,mode:"cors",
  redirect:"follow",referrer:"about:client",referrerPolicy:""};
 const verify=(req,expected)=>{
  for(const [key,value] of Object.entries(expected))check(req[key]===value,key+"="+req[key])
 };
 verify(new Request(url,{destination:"image",isHistoryNavigation:true,isReloadNavigation:true}),defaults);
 for(const key of Object.keys(defaults)){
  const d=Object.getOwnPropertyDescriptor(Request.prototype,key);
  check(d.get&&!d.set&&d.enumerable&&d.configurable,key)
 }
 const attr=Object.getOwnPropertyDescriptor(Request.prototype,"attribute");
 check(attr.value===undefined&&!attr.writable&&!attr.configurable&&attr.enumerable&&"value" in attr,"attribute");
 const options={cache:"only-if-cached",credentials:"include",integrity:"123",keepalive:true,
  mode:"same-origin",redirect:"manual",referrer:url+"page#part",referrerPolicy:"origin"};
 const req=new Request(url,{...options,referrer:"https://EXAMPLE.test:443/page#part",integrity:123,keepalive:1,method:"POST",body:"data"});
 const copy=req.clone();
 verify(copy,{...defaults,...options});
 const moved=new Request(req,{unknown:1,headers:undefined});
 verify(moved,options);
 check(await copy.text()==="data"&&await moved.text()==="data","clone body");
 const src=new Request(url,options);
 verify(new Request(src,{headers:{}}),{...options,referrer:"about:client",referrerPolicy:""});
 verify(new Request(src,{referrer:"",keepalive:null,integrity:null}),{referrer:"",referrerPolicy:"",keepalive:false,integrity:"null"});
 const rejects=(init,input=url)=>{
  try{new Request(input,init)}catch(e){if(e instanceof TypeError)return;throw e}
  throw new Error("accepted "+Object.keys(init))
 };
 for(const key of ["cache","credentials","mode","redirect","referrerPolicy"])rejects({[key]:"invalid"});
 rejects({mode:"navigate"});
 rejects({cache:"only-if-cached"});
 rejects({mode:"cors"},src);
 rejects({referrer:"/relative"});
 rejects({integrity:Symbol()});
 rejects({mode:"no-cors",method:"PUT"});
 const stream={body:new ReadableStream(),method:"POST",duplex:"half"};
 rejects({...stream,keepalive:true});
 rejects({...stream,mode:"no-cors"});
 const streamed=new Request(url,stream);
 rejects({mode:"no-cors"},streamed);
 rejects({headers:[["x","a","b"]]},streamed);
 check(!streamed.bodyUsed&&!streamed.body.locked,"failed transfer");
 const text=new Request(url,{mode:"no-cors",method:"POST",body:"ok"});
 check(await text.clone().text()==="ok","no-cors clone")
})`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Call(ctx, &Function{fn.(*Reference)}, nil); err != nil {
		t.Fatal(err)
	}
}
