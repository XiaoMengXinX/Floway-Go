package host

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
)

// Use -benchtime=36000x to include long QuickJS collection intervals.
func BenchmarkRealmHonoZod(b *testing.B) {
	r, err := newRealm()
	if err != nil {
		b.Fatal(err)
	}
	defer r.close()
	mod, err := r.load(b.Context(), "file:///demo/index.mjs", plugins.LoadOptions{PluginID: "demo", HostImport: ServerImport, Source: `
 export default h=>({setup(ctx){
  const {zValidator}=h("@floway-dev/gateway-runtime"),{z}=h("zod");
  const app=new (h("hono").Hono)();
  ctx.registerControlRoutes(app);
  app.post("/chat/:id",zValidator("json",z.object({model:z.string(),a:z.array(z.number())})),
   c=>c.json({id:c.req.param("id"),model:c.req.valid("json").model}));
 }})`})
	if err != nil {
		b.Fatal(err)
	}
	var app ControlRoutes
	register := ControlRoutesCallback("demo", true, func(routes ControlRoutes) { app = routes })
	if err := mod.Setup(b.Context(), object("registerControlRoutes", register)); err != nil {
		b.Fatal(err)
	}
	var longest time.Duration
	for b.Loop() {
		start := time.Now()
		req := httptest.NewRequest("POST", "https://test.invalid/api/plugins/demo/ext/chat/12", strings.NewReader(`{"model":"example","a":[1,2,3,4]}`))
		req.Header.Set("Content-Type", "application/json")
		handler, err := app.Prepare(req, object("user", object("id", 42)))
		if err != nil {
			b.Fatal(err)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != 200 || w.Body.String() != `{"id":"12","model":"example"}` {
			b.Fatal(w.Code, w.Body.String())
		}
		longest = max(longest, time.Since(start))
	}
	b.ReportMetric(float64(longest.Microseconds()), "max-us")
}
