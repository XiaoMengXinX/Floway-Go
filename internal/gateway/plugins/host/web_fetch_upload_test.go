package host

import (
	"context"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
)

func TestFetchUpload(t *testing.T) {
	r := testRealm(t)
	for _, tc := range []struct{ name, script string }{
		{"abort", `
 for(const immediate of [true,false]){
  const controller=new AbortController(),reason={stop:true},pulled=Promise.withResolvers();
  const cancelled=[];
  const body=new ReadableStream({
   pull(){pulled.resolve()},
   cancel(e){cancelled.push(e);return immediate?new Promise(()=>{}):Promise.reject(new Error("cancel"))}
  },{highWaterMark:0});
  const pending=fetch(url,{method:"POST",body,duplex:"half",signal:controller.signal});
  if(!immediate)await pulled.promise;
  controller.abort(reason);
  const error=await pending.catch(e=>e);
  check(error===reason,"abort reason");
  check(cancelled.length===1&&cancelled[0]===reason,"upload cancellation");
  check(!body.locked,"reader still locked");
  const reader=body.getReader();
  check((await reader.read()).done,"upload source still open");
  reader.releaseLock()
 }`},
		{"duplex", `
 for(const duplex of [undefined,"full",null]){
  const body=new ReadableStream({start(c){c.close()}});
  const init={method:"POST",body,duplex};
  let error;
  try{new Request(url,init)}catch(e){error=e}
  check(error instanceof TypeError,"Request accepted duplex "+duplex);
  check(await fetch(url,init).catch(e=>e) instanceof TypeError,"fetch accepted duplex "+duplex);
  check(!body.locked,"invalid request locked body")
 }
 const req=new Request(url,{method:"POST",body:new Blob(["ok"]).stream(),duplex:"half"});
 check(req.duplex==="half"&&await new Request(req).text()==="ok","inherited stream body")`},
		{"readError", `
 const reason=new Error("read");
 const body=new ReadableStream({pull(c){c.error(reason)}});
 const error=await fetch(url,{method:"POST",body,duplex:"half"}).catch(e=>e);
 check(error===reason&&!body.locked,"upload read error")`},
		{"success", `
 const body=ReadableStream.from([Uint8Array.of(65),Uint8Array.of(66)]);
 const response=await fetch(url,{method:"POST",body,duplex:"half"});
 check(response.status===204&&!body.locked,"upload completion")`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			fetch := fetcher(func(ctx context.Context, _ string, init httpx.FetchInit) (*httpx.Response, error) {
				body, err := httpx.ReadReplayableBody(ctx, init.Body)
				if tc.name != "success" || err != nil || string(body) != "AB" {
					t.Errorf("unexpected upload %q, error %v", body, err)
				}
				return &httpx.Response{Status: 204, Headers: httpx.NewHeaders(nil)}, nil
			})
			fn, err := r.run(ctx, "evaluate", `(async fetch=>{
 const url="https://example.test/",check=(ok,msg)=>{if(!ok)throw new Error(msg)};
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
