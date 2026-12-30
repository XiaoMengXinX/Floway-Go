package host

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
)

type blockedFetchBody struct {
	first   bool
	waiting chan struct{}
	closed  chan struct{}
}

func (b *blockedFetchBody) Read(p []byte) (int, error) {
	if !b.first {
		b.first = true
		p[0] = 65
		return 1, nil
	}
	close(b.waiting)
	<-b.closed
	return 0, io.EOF
}

func (b *blockedFetchBody) Close() error {
	close(b.closed)
	return nil
}

func TestFetchAbort(t *testing.T) {
	for _, tc := range []struct{ stage, action string }{
		{"headers", "abort"},
		{"headers", "timeout"},
		{"body", "abort"},
		{"body", "timeout"},
		{"body", "cancel"},
	} {
		t.Run(tc.stage+"/"+tc.action, func(t *testing.T) {
			r := testRealm(t)
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			body := &blockedFetchBody{waiting: make(chan struct{}), closed: make(chan struct{})}
			stopped := make(chan struct{})
			fetch := fetcher(func(req context.Context, _ string, _ httpx.FetchInit) (*httpx.Response, error) {
				context.AfterFunc(req, func() { close(stopped) })
				if tc.stage == "headers" {
					close(body.waiting)
					<-req.Done()
					// A response racing cancellation still needs to be closed.
				}
				return &httpx.Response{Status: 200, Headers: httpx.NewHeaders(nil), Body: body}, nil
			})
			wait := asyncCallback(func(ctx context.Context, _ []any) (any, error) {
				select {
				case <-body.waiting:
					return nil, nil
				case <-ctx.Done():
					return nil, context.Cause(ctx)
				}
			})
			fn, err := r.run(ctx, "evaluate", `(async(fetch,wait,stage,action)=>{
 const timeout=action==="timeout";
 const ctl=new AbortController(),reason=new Error("stop");
 const signal=timeout?AbortSignal.timeout(50):ctl.signal;
 const response=fetch("https://example.test/",{signal});
 let pending=response,reader;
 if(stage==="body"){
  reader=(await response).body.getReader();
  const first=await reader.read();
  if(first.done||first.value[0]!==65)throw new Error("first chunk");
  pending=reader.read()
 }
 await wait();
 if(action==="cancel"){
  await reader.cancel();
  if(!(await pending).done)throw new Error("reader still active");
  await reader.closed;
  return
 }
 if(!timeout)ctl.abort(reason);
 const rejected=async p=>{
  try{await p}catch(e){
   if(e!==signal.reason||(timeout?e.name!=="TimeoutError":e!==reason))throw new Error("wrong rejection: "+e);
   return
  }
  throw new Error("operation fulfilled after abort")
 };
 await rejected(pending);
 if(reader){await rejected(reader.closed);await rejected(reader.read())}
})`)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Call(ctx, &Function{fn.(*Reference)}, nil, fetch, wait, tc.stage, tc.action); err != nil {
				t.Fatal(err)
			}
			select {
			case <-stopped:
			case <-ctx.Done():
				t.Fatal("transport still active")
			}
			select {
			case <-body.closed:
			case <-ctx.Done():
				t.Fatal("body still open")
			}
		})
	}
}
