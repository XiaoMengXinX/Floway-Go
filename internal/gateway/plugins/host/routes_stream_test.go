package host

import (
	"context"
	"errors"
	"github.com/XiaoMengXinX/Floway-Go/internal/logcapture"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
)

func streamRoutes(t *testing.T, handler string) *Routes {
	t.Helper()
	r := testRealm(t)
	f, err := r.run(t.Context(), "evaluate", `h=>new (h("hono").Hono)().get("/",c=>{
 const signal=globalThis.signal=c.req.raw.signal;
 globalThis.events=[];
 signal.addEventListener("abort",()=>events.push(signal.reason));
 `+handler+`
})`)
	if err != nil {
		t.Fatal(err)
	}
	app, err := Call(t.Context(), &Function{f.(*Reference)}, nil, ServerImport)
	if err != nil {
		t.Fatal(err)
	}
	return &Routes{Reference: app.(*Reference)}
}

func checkRouteEvents(t *testing.T, routes *Routes, want string) {
	t.Helper()
	got, err := routes.realm.run(t.Context(), "inspect", routes.Reference, `()=>[signal.aborted,globalThis.stream?.locked,...events].join("|")`)
	if err != nil || got != want {
		t.Fatalf("request state = %v, %v, want %q", got, err, want)
	}
}

func TestRouteStreamChunks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		routes := streamRoutes(t, `return c.body(globalThis.stream=new ReadableStream({
 start(ctrl){ctrl.enqueue("hello\ud800");ctrl.enqueue(new Uint8Array([0,65,255]).subarray(1));ctrl.close()}
}))`)
		ctx, cancel := context.WithCancel(t.Context())
		w := httptest.NewRecorder()
		routes.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/", nil))
		cancel()
		synctest.Wait()
		if w.Code != 200 || w.Body.String() != "hello\uFFFDA\xff" {
			t.Fatalf("response = %d %q", w.Code, w.Body.String())
		}
		checkRouteEvents(t, routes, "false|false")
	})
}

func TestRouteStreamFailure(t *testing.T) {
	for _, tc := range []struct{ name, action, want string }{
		{"read", `ctrl.error(new Error("boom"))`, "false|false"},
		{"object", `ctrl.enqueue({})`, "false|false|cancel"},
		{"null", `ctrl.enqueue(null)`, "false|false|cancel"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			routes := streamRoutes(t, `let first=true;
 return c.body(globalThis.stream=new ReadableStream({
 pull(ctrl){if(first){first=false;ctrl.enqueue(new Uint8Array([65]))}else{`+tc.action+`}},
 cancel(){events.push("cancel")}
 },{highWaterMark:0}))`)
			w := httptest.NewRecorder()
			defer func() {
				if v := recover(); v != http.ErrAbortHandler || w.Code != 200 || w.Body.String() != "A" {
					t.Errorf("panic = %v, response = %d %q", v, w.Code, w.Body.String())
				}
				checkRouteEvents(t, routes, tc.want)
			}()
			routes.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		})
	}
}

func TestRouteDisconnect(t *testing.T) {
	for _, tc := range []struct{ name, handler string }{
		{"handler", `return new Promise(resolve=>signal.onabort=()=>resolve(response()))`},
		{"stream", `return response()`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				routes := streamRoutes(t, `function response(){return c.body(globalThis.stream=new ReadableStream({
 cancel(){events.push("cancel");return new Promise(()=>{})}
 }))}`+tc.handler)
				ctx, cancel := context.WithCancelCause(t.Context())
				result := make(chan error, 1)
				go func() {
					_, _, write, err := routes.PrepareAction(httptest.NewRequestWithContext(ctx, "GET", "/", nil))
					if err == nil {
						err = write(httptest.NewRecorder())
					}
					result <- err
				}()
				synctest.Wait()
				cause := errors.New("Error: aborted")
				cancel(cause)
				if err := <-result; err != cause {
					t.Errorf("result = %v, want disconnect cause", err)
				}
				synctest.Wait()
				checkRouteEvents(t, routes, "true|false|Error: aborted|cancel")
			})
		})
	}
}

type failedRouteWriter struct {
	*httptest.ResponseRecorder
	err error
}

func (w failedRouteWriter) Write([]byte) (int, error) { return 0, w.err }

func TestRouteStreamWriteFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		routes := streamRoutes(t, `return c.body(globalThis.stream=new ReadableStream({
 start(ctrl){ctrl.enqueue("A")},
 cancel(reason){events.push(reason.message);throw new Error("cleanup")}
}))`)
		ctx, cancel := context.WithCancel(t.Context())
		_, _, write, err := routes.PrepareAction(httptest.NewRequestWithContext(ctx, "GET", "/", nil))
		if err != nil {
			t.Fatal(err)
		}
		failure := errors.New("write failed")
		if err := write(failedRouteWriter{httptest.NewRecorder(), failure}); err != failure {
			t.Fatalf("write = %v", err)
		}
		cancel()
		synctest.Wait()
		checkRouteEvents(t, routes, "false|false|write failed")
	})
}

func TestRouteStreamCompletion(t *testing.T) {
	for _, tc := range []struct{ name, method, handler, want string }{
		{"prepared", "GET", `return c.body(globalThis.stream=new ReadableStream({cancel(){events.push("cancel")}}))`, "true|false|Error: aborted|cancel"},
		{"head", "HEAD", `return c.body(globalThis.stream=new ReadableStream({pull(){events.push("pull")},cancel(){events.push("cancel")}},{highWaterMark:0}))`, "false|false"},
		{"empty", "GET", `return c.body(null,204)`, "false|"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				routes := streamRoutes(t, tc.handler)
				ctx, cancel := context.WithCancelCause(t.Context())
				_, _, _, err := routes.PrepareAction(httptest.NewRequestWithContext(ctx, tc.method, "/", nil))
				if err != nil {
					t.Fatal(err)
				}
				cancel(errors.New("Error: aborted"))
				synctest.Wait()
				checkRouteEvents(t, routes, tc.want)
			})
		})
	}
}

func TestRouteAlreadyCanceled(t *testing.T) {
	routes := streamRoutes(t, `events.push(signal.aborted,signal.reason);return c.body(null)`)
	ctx, cancel := context.WithCancelCause(t.Context())
	cause := errors.New("Error: aborted")
	cancel(cause)
	_, _, _, err := routes.PrepareAction(httptest.NewRequestWithContext(ctx, "GET", "/", nil))
	if err != cause {
		t.Fatalf("prepare = %v", err)
	}
	checkRouteEvents(t, routes, "true||true|Error: aborted")
}

func TestRouteStreamFirstReadError(t *testing.T) {
	routes := streamRoutes(t, `return c.body(globalThis.stream=new ReadableStream({pull(c){c.error(Error("boom"))}},{highWaterMark:0}))`)
	w := httptest.NewRecorder()
	var logged []error
	defer logcapture.Start(func(level string, args []any) {
		if level == "error" && len(args) == 1 {
			if err, ok := args[0].(error); ok {
				logged = append(logged, err)
			}
		}
	})()
	defer func() {
		if v := recover(); v != http.ErrAbortHandler || !w.Flushed || w.Code != 200 || w.Body.Len() != 0 || len(logged) != 1 || logged[0].Error() != "boom" {
			t.Errorf("panic=%v, flushed=%v status=%d body=%q errors=%v", v, w.Flushed, w.Code, w.Body.String(), logged)
		}
	}()
	routes.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
}
