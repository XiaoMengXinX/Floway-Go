package host

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"testing"
	"testing/synctest"
)

func TestPluginWebSocketBlockedWrite(t *testing.T) {
	for _, tc := range []struct {
		name, start, event, late, want string
	}{
		{"close then abort", "close", "abort", "resolve", "1011 closed=1011 clean=false aborted=true send=pending"},
		{"abort with pending sink", "close", "abort", "", "1011 closed=1011 clean=false aborted=true send=pending"},
		{"close then protocol error", "close", "invalid", "resolve", "1000 closed=1000 clean=true aborted=false send=pending"},
		{"send then EOF then abort", "send", "abort", "resolve", "1006 closed=1006 clean=false aborted=true send=stop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := testRealm(t)
				accept := callback(func(_ context.Context, args []any) (any, error) {
					hash := sha1.Sum([]byte(args[0].(string) + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
					return base64.StdEncoding.EncodeToString(hash[:]), nil
				})
				setup, err := r.run(t.Context(), "evaluate", `async (imports,accept)=>{
 const gate=Promise.withResolvers();
 let ctrl,signal,closed,sent,closeDone=false;
 const canceled=Promise.withResolvers();
 const readable=new ReadableStream({start(c){ctrl=c},cancel(){return canceled.promise}});
 const writable=new WritableStream({write(data,c){
  if(data[0]===71){
   const key=/Sec-WebSocket-Key: (.+)/i.exec(new TextDecoder().decode(data))[1];
   ctrl.enqueue(new TextEncoder().encode("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+accept(key)+"\r\n\r\n"));
   return
  }
  signal=c.signal;
  signal.addEventListener("abort",()=>canceled.resolve());
  return gate.promise
 }});
 const ws=await imports("@floway-dev/http").wsConnectOnStream({readable,writable},{host:"h",path:"/"});
 ws.closed.then(info=>closed=info);
 return action=>{
  switch(action){
   case "close":ws.close(1000,"bye").then(()=>closeDone=true);return;
   case "send":ws.sendBinary(new Uint8Array([1])).then(()=>sent="ok",e=>sent=e.message);return;
   case "invalid":return ctrl.enqueue(new Uint8Array([0xc1,0]));
   case "eof":return ctrl.close();
   case "abort":return ws.abort(Error("stop"));
   case "resolve":return gate.resolve();
   case "reject":return gate.reject(Error("late"));
   case "blocked":return signal?.aborted===false && ws.isOpen && !closed && !closeDone;
   case "code":return ws.closeInfo?.code;
   case "state":return ws.closeInfo?.code+" closed="+closed?.code+" clean="+closed?.wasClean+
     " aborted="+signal?.aborted+" send="+(sent??"pending")
  }
 }
}`)
				if err != nil {
					t.Fatal(err)
				}
				step, err := Call(t.Context(), &Function{setup.(*Reference)}, nil, ServerImport, accept)
				if err != nil {
					t.Fatal(err)
				}
				run := func(action string) any {
					t.Helper()
					v, err := Call(t.Context(), step, nil, action)
					if err != nil {
						t.Fatal(err)
					}
					synctest.Wait()
					return v
				}
				run(tc.start)
				if got := run("blocked"); got != true {
					t.Errorf("during write = %v", got)
				}
				if tc.start == "send" {
					run("eof")
					if got := run("code"); integer(got) != 1006 {
						t.Errorf("during drain = %v", got)
					}
				}
				run(tc.event)
				if tc.event == "invalid" {
					if run("blocked") != true {
						t.Fatal("second close bypassed the blocked first write")
					}
				} else if got := run("state"); got != tc.want {
					t.Errorf("before release = %v, want %s", got, tc.want)
				}
				if tc.late == "" {
					return
				}
				run(tc.late)
				if got := run("state"); got != tc.want {
					t.Errorf("after release = %v, want %s", got, tc.want)
				}
			})
		})
	}
}
