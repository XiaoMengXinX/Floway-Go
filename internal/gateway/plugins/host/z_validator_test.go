package host

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestZValidatorTargets(t *testing.T) {
	app := loadControlRoutes(t, `
 const {zValidator}=h("@floway-dev/gateway-runtime"),{z}=h("zod");
 const region=z.object({"X-Region":z.string()}).transform(async v=>v["X-Region"].toUpperCase());
 app.post("/header",zValidator("header",region),c=>c.text(c.req.valid("header")));
 app.post("/early",zValidator("query",z.any().transform(()=>new Response("early",{status:202}))),c=>c.text("continued"));
 app.post("/issues",zValidator("query",z.object({a:z.string("first"),b:z.string("second")})),c=>c.text("continued"));
 for(const target of ["query","json","form","cookie"]){
  app.post("/"+target,zValidator(target,z.any()),c=>{
   const value=c.req.valid(target);
   return c.json([value,Object.getPrototypeOf(value)===Object.prototype,c.req.raw.bodyUsed])
  })
 }
 app.post("/local",()=>app.request("/cookie",{method:"POST",headers:{Cookie:'flavor=iced%20tea; flavor=hot; code="x=y"; invalid; __proto__=ok'}}));
 `)
	for _, tc := range []struct {
		path, media, body string
		status            int
		want              string
	}{
		{"/header", "", "", 200, "EAST"},
		{"/early", "", "", 202, "early"},
		{"/issues", "", "", 400, `{"error":"first"}`},
		{"/query?=ignored&__proto__=a&tag=one&tag=two&flag", "", "", 200, `[{"__proto__":"a","tag":["one","two"],"flag":""},true,false]`},
		{"/json", "text/plain", "{", 200, `[{},true,false]`},
		{"/json", "application/json", `{"__proto__":"text"}`, 200, `[{"__proto__":"text"},true,true]`},
		{"/form", "text/plain", "id=1", 200, `[{},true,false]`},
		{"/form", "application/x-www-form-urlencoded", "id=1&id=2&tag[]=x&user.id=7", 200, `[{"id":["1","2"],"tag[]":["x"],"user.id":"7"},false,true]`},
		{"/cookie", "", "", 200, `[{},true,false]`},
		{"/local", "", "", 200, `[{"flavor":"iced tea","code":"x=y","__proto__":"ok"},false,false]`},
	} {
		t.Run(tc.path+"/"+tc.media, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/api/plugins/demo/ext"+tc.path, strings.NewReader(tc.body))
			if tc.media != "" {
				r.Header.Set("Content-Type", tc.media)
			}
			r.Header.Set("X-Region", "east")
			r.Header.Set("Cookie", "hidden=value")
			response, err := app.Prepare(r, object("user", object()))
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			response.ServeHTTP(w, r)
			if w.Code != tc.status || w.Body.String() != tc.want {
				t.Fatalf("got %d %s, want %d %s", w.Code, w.Body, tc.status, tc.want)
			}
		})
	}
}
