package host

import "testing"

func TestFetchBodies(t *testing.T) {
	ctx := t.Context()
	fn, err := testRealm(t).run(ctx, "evaluate", `(async()=>{
 const check=(value,name)=>{if(!value)throw new Error(name)};
 const url="https://example.test/";
 const source=new Uint8Array([65]);
 const response=new Response(source);
 source[0]=66;
 const reader=response.body.getReader();
 check(!response.bodyUsed,"lock alone");
 await response.text().then(()=>{throw new Error("locked read")},e=>check(e instanceof TypeError,"locked error"));
 check(!response.bodyUsed,"failed read");
 reader.releaseLock();
 check(await response.text()==="A"&&response.body.locked,"copied bytes");
 const req=new Request(url,{method:"POST",body:new Blob(["hello"]).stream(),duplex:"half"});
 const copy=req.clone();
 check(!req.bodyUsed&&!copy.bodyUsed,"tee");
 check(await copy.text()==="hello"&&await req.text()==="hello","stream clone");
 const original=new Request(url,{method:"POST",body:"payload"});
 const moved=new Request(original);
 check(original.bodyUsed&&original.body.locked&&await moved.text()==="payload","request transfer");
 const direct=new Response("fresh");
 const r=direct.body.getReader();
 await r.read();r.releaseLock();
 check(direct.bodyUsed,"direct read");
 for(const used of [direct,req]){
  let failed=false;
  try{used.clone()}catch(e){failed=e instanceof TypeError}
  check(failed,"clone consumed")
 }
 const empty=new Response();
 check(await empty.text()===""&&!empty.bodyUsed&&await empty.text()==="","null body");
 const stream=new Response("text").textStream();
 check((await stream.getReader().read()).value==="text","decoded stream");
 check(Response.error().clone().status===0,"error clone");
 for(const x of [empty,req]){
  check(Object.keys(x).length===0,"instance properties");
  const proto=Object.getPrototypeOf(x);
  for(const name of ["body","headers","bodyUsed"]){
   const d=Object.getOwnPropertyDescriptor(proto,name);
   check(d.get&&!d.set&&d.enumerable,name)
  }
 }
})`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Call(ctx, &Function{fn.(*Reference)}, nil); err != nil {
		t.Fatal(err)
	}
}
