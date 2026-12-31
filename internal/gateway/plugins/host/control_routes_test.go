package host

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
)

func loadControlRoutes(t *testing.T, routes string) *ControlRoutes {
	t.Helper()
	realm := testRealm(t)
	mod, err := realm.load(t.Context(), "file:///control/index.mjs", plugins.LoadOptions{PluginID: "demo", HostImport: ServerImport, Source: `
 export default h=>({setup(ctx){
 const app=new (h("hono").Hono)();
 ctx.registerControlRoutes(app);
 ` + routes + `
 }})`})
	if err != nil {
		t.Fatal(err)
	}
	var app *ControlRoutes
	if err := mod.Setup(t.Context(), object("registerControlRoutes", ControlRoutesCallback("demo", true, func(routes ControlRoutes) { app = &routes }))); err != nil {
		t.Fatal(err)
	}
	if app == nil {
		t.Fatal("missing control app")
	}
	return app
}

func TestControlRoutesRequest(t *testing.T) {
	app := loadControlRoutes(t, `
 app.post("/echo/:id",async c=>{
  const auth=c.get("auth");
  return c.json([c.req.url,c.req.path,c.req.param("id"),c.req.method,await c.req.text(),c.req.header(),Object.keys(c.var),c.env===undefined,Object.isFrozen(auth),Object.isFrozen(auth.user),auth.user.id],201)
 });
 app.get("/",c=>c.text(c.req.raw.body===null?"empty":"body"));
 app.notFound(c=>c.text("custom notFound",404));
 app.get("/add",c=>{app.get("/late",c=>c.text("late"));return c.text(c.req.url)});
 app.get("/fail",()=>{throw new Error("route failure")});
 app.get("/foreign",()=>{class HTTPException extends Error{status=422}throw new HTTPException("foreign")});
 `)
	for _, tc := range []struct {
		method, path string
		status       int
		body         string
	}{
		{"POST", "%65xt/echo/a%2Fb?x=1&key=secret&x=2&%6Bey=b", 201, `["https://test.invalid/api/plugins/demo/%65xt/echo/a%2Fb?x=1&x=2","/echo/a%2Fb","a/b","POST","payload",{"host":"test.invalid","x-test":"hello"},["auth"],true,true,true,42]`},
		{"GET", "ext", 200, "empty"},
		{"HEAD", "ext/", 200, ""},
		{"GET", "ext/add?x=a%20b", 200, "https://test.invalid/api/plugins/demo/ext/add?x=a%20b"},
		{"GET", "ext/late", 404, "404 Not Found"},
		{"GET", "ext/unknown", 404, "404 Not Found"},
		{"GET", "ext/fail", 500, "route failure"},
		{"GET", "ext/foreign", 500, "foreign"},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "https://test.invalid/api/plugins/demo/"+tc.path, strings.NewReader("payload"))
			for _, k := range strings.Fields("api-key authorization cookie proxy-authorization set-cookie x-api-key x-floway-admin-key x-floway-session x-goog-api-key") {
				req.Header.Set(k, "filtered")
			}
			req.Header.Set("X-Test", "hello")
			response, err := app.Prepare(req, object("user", object("id", 42)))
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			response.ServeHTTP(w, req)
			if tc.status == 500 {
				var result struct {
					Error struct{ Type, Message, Path, Method string }
				}
				if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 500 || result.Error.Type != "internal_error" || result.Error.Message != tc.body || result.Error.Path != strings.TrimPrefix(tc.path, "ext") || result.Error.Method != tc.method {
					t.Fatalf("got %d %s", w.Code, w.Body)
				}
				return
			}
			if w.Code != tc.status || w.Body.String() != tc.body {
				t.Fatalf("got %d %s", w.Code, w.Body)
			}
		})
	}
}

func TestControlRoutesMiddleware(t *testing.T) {
	app := loadControlRoutes(t, `
 app.use(async(c,next)=>{c.header("X-Route",c.req.path);await next()});
 app.onError((err,c)=>c.text(err.message,418));
 app.get("/fail",()=>{throw new Error("tea")});
 `)
	for _, tc := range []struct {
		path   string
		status int
		body   string
	}{
		{"/fail", 418, "tea"}, {"/fail/", 404, "404 Not Found"}, {"/unknown", 404, "404 Not Found"},
	} {
		req := httptest.NewRequest("GET", "/api/plugins/demo/ext"+tc.path, nil)
		response, err := app.Prepare(req, object("user", object()))
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		response.ServeHTTP(w, req)
		if w.Code != tc.status || w.Body.String() != tc.body || w.Header().Get("X-Route") != tc.path {
			t.Fatalf("%s: %d %s %v", tc.path, w.Code, w.Body, w.Header())
		}
	}
}

func TestControlRoutesStreaming(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		app := loadControlRoutes(t, `
 app.post("/",c=>c.body(c.req.raw.body));
 app.get("/wait",c=>new Promise(resolve=>{
  c.req.raw.signal.addEventListener("abort",()=>{globalThis.aborted=true;resolve(c.text("done"))})
 }));
 `)
		reader, writer := io.Pipe()
		defer reader.Close()
		req := httptest.NewRequest("POST", "/api/plugins/demo/ext", reader)
		response, err := app.Prepare(req, object("user", object()))
		if err != nil {
			t.Fatal(err)
		}
		go func() { defer writer.Close(); _, _ = io.WriteString(writer, "content") }()
		w := httptest.NewRecorder()
		response.ServeHTTP(w, req)
		if w.Body.String() != "content" {
			t.Fatal(w.Body.String())
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, err := app.Prepare(httptest.NewRequestWithContext(ctx, "GET", "/api/plugins/demo/ext/wait", nil), object("user", object()))
			done <- err
		}()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		synctest.Wait()
		aborted, err := app.app.realm.run(t.Context(), "inspect", app.app, "()=>globalThis.aborted")
		if err != nil || aborted != true {
			t.Fatalf("abort signal: %v, %v", aborted, err)
		}
	})
}

func TestControlRoutesValidation(t *testing.T) {
	app := loadControlRoutes(t, `
 const {zValidator}=h("@floway-dev/gateway-runtime"),{z}=h("zod");
 app.post("/headers",zValidator("header",z.object({"X-Region":z.string()})),c=>c.json(c.req.valid("header")));
 app.post("/validated",zValidator("json",z.any()),c=>c.json(c.req.valid("json")));
 app.post("/raw",async c=>c.json(await c.req.json()));
 app.post("/items/:id",zValidator("param",z.object({id:z.string()})),zValidator("header",z.looseObject({})),zValidator("query",z.any()),zValidator("cookie",z.any()),async c=>{
  const headers=c.req.valid("header");
  return c.json([c.req.valid("param"),headers["x-field"],headers.cookie,c.req.valid("query"),c.req.valid("cookie"),c.req.raw.bodyUsed,await c.req.json()])
 });
 app.post("/repeat",zValidator("json",z.any()),async c=>{
  const [text,data,bytes,buffer,blob]=await Promise.all([c.req.text(),c.req.json(),c.req.bytes(),c.req.arrayBuffer(),c.req.blob()]);
  return c.json([c.req.valid("json"),text,data,bytes.length,buffer.byteLength,blob.type,await blob.text(),c.req.raw.bodyUsed])
 });
 app.post("/form",zValidator("form",z.any()),async c=>c.json([c.req.valid("form"),await c.req.parseBody(),await c.req.parseBody({all:true,dot:true}),(await c.req.formData()).getAll("x"),await c.req.text()]));
 app.post("/file",zValidator("form",z.any()),async c=>{
  const file=c.req.valid("form").upload;
  return c.json([file.name,file.type,await file.text(),(await c.req.formData()).get("upload")===file])
 });
 `)
	for _, tc := range []struct {
		path, media, body string
		status            int
		want              string
	}{
		{"/items/42?x=1&key=secret&x=2", "application/json", `{"id":"17"}`, 200, `[{"id":"42"},"hello",null,{"x":["1","2"]},{},false,{"id":"17"}]`},
		{"/items/42?x=1", "application/json, text/plain", `{}`, 200, `[{"id":"42"},"hello",null,{"x":"1"},{},false,{}]`},
		{"/repeat", "application/json", `{ "n": 1 }`, 200, `[{"n":1},"{ \"n\": 1 }",{"n":1},10,10,"application/json","{ \"n\": 1 }",true]`},
		{"/headers", "text/plain", "", 200, `{"X-Region":"east"}`},
		{"/form", "application/x-www-form-urlencoded", "tags[]=a&tags[]=b&title=Hi", 200, `[{"tags[]":["a","b"],"title":"Hi"},{"tags[]":["a","b"],"title":"Hi"},{"tags[]":["a","b"],"title":"Hi"},[],"tags[]=a&tags[]=b&title=Hi"]`},
		{"/form", "application/x-www-form-urlencoded", "x=a+b&x=c&user.id=7", 200, `[{"x":["a b","c"],"user.id":"7"},{"x":"c","user.id":"7"},{"x":["a b","c"],"user":{"id":"7"}},["a b","c"],"x=a+b&x=c&user.id=7"]`},
		{"/file", "multipart/form-data; boundary=B", "--B\r\nContent-Disposition: form-data; name=\"upload\"; filename=\"note.txt\"\r\nContent-Type: text/plain\r\n\r\nabc\r\n--B--\r\n", 200, `["note.txt","text/plain","abc",true]`},
		{"/form", "multipart/form-data", "bad", 400, `{"error":"Malformed FormData request.`},
		{"/validated", "application/json", "{", 400, `{"error":"Malformed JSON in request body"}`},
		{"/validated", "application/json, text/plain", "{}", 400, `{"error":"Invalid Content-Type"}`},
		{"/validated", "text/plain", "{", 200, `{}`},
		{"/validated", "application/x+json", `{"ok":true}`, 200, `{"ok":true}`},
		{"/raw", "application/json", "{", 500, `"type":"internal_error"`},
	} {
		r := httptest.NewRequest("POST", "/api/plugins/demo/ext"+tc.path, strings.NewReader(tc.body))
		r.Header.Set("Content-Type", tc.media)
		r.Header.Set("X-Field", "hello")
		r.Header.Set("X-Region", "east")
		r.Header.Set("Cookie", "hidden=value")
		response, err := app.Prepare(r, object("user", object()))
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		response.ServeHTTP(w, r)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatalf("%s %s: %d %s", tc.path, tc.media, w.Code, w.Body)
		}
	}
}

func TestControlRoutesErrorCause(t *testing.T) {
	app := loadControlRoutes(t, `
 app.get("/",()=>{throw new Error("outer",{cause:new TypeError("inner",{cause:new Error("root",{cause:42n})})})});
 `)
	req := httptest.NewRequest("GET", "/api/plugins/demo/ext", nil)
	response, err := app.Prepare(req, object("user", object()))
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	response.ServeHTTP(w, req)
	var result struct {
		Error struct {
			Cause struct {
				Name, Message, Stack string
				Cause                struct{ Name, Message, Cause string }
			}
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	inner := result.Error.Cause
	if w.Code != 500 || inner.Name != "TypeError" || inner.Message != "inner" || inner.Stack == "" || inner.Cause.Name != "Error" || inner.Cause.Message != "root" || inner.Cause.Cause != "42" {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}

func TestControlRoutesBodyReadCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		app := loadControlRoutes(t, `
 app.post("/",async c=>c.json(await Promise.all([c.req.text(),c.req.bytes()])));
 `)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		reader, writer := io.Pipe()
		defer writer.Close()
		req := httptest.NewRequestWithContext(ctx, "POST", "/api/plugins/demo/ext", reader)
		done := make(chan error, 1)
		go func() { _, err := app.Prepare(req, object("user", object())); done <- err }()
		if _, err := io.WriteString(writer, strings.Repeat("a", 65537)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("returned before end of body: %v", err)
		default:
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		synctest.Wait()
		if _, err := io.WriteString(writer, "more"); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("write after cancel: %v", err)
		}
	})
}
