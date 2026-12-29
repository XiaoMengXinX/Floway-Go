package host

import (
	"testing"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

// Inspect all modules in declaration order so sameAs always points to the
// first export, even when a single test case is selected with -run.
func TestServerImport(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := testRealm(t)
	module, err := r.load(ctx, "file:///inspect/index.mjs", plugins.LoadOptions{
		PluginID: "inspect", HostImport: ServerImport,
		Source: `export default resolve=>({
    setup({names,packages,record}){
     const seen=new Map(),ZodType=resolve("zod").ZodType;
     for(const spec of names){
      const ns=resolve(spec),hashes=packages[spec];
      const exports=Object.entries(ns).map(([key,v])=>{
       const fn=typeof v==="function";
       const type=fn?(/^class\b/.test(Function.prototype.toString.call(v))?"class":v.constructor.name):
        v instanceof ZodType?"Zod":Array.isArray(v)?"Array":v instanceof Set?"Set":v instanceof RegExp?"RegExp":typeof v;
       const item={key,type,...fn?{name:v.name,length:v.length}:{},hasHash:Object.hasOwn(hashes,key)};
       if(fn||v!==null&&typeof v==="object"){
        if(seen.has(v))item.sameAs=seen.get(v);
        else seen.set(v,spec+"#"+key)
       }
       return item
      });
      record({spec,data:{frozen:Object.isFrozen(ns),ordinary:Object.getPrototypeOf(ns)===Object.prototype,
       stable:ns===resolve(spec),exports,compatOnly:Object.keys(hashes).filter(k=>!Object.hasOwn(ns,k)).sort()}})
     }
    }
  })`,
	})
	if err != nil {
		t.Fatal(err)
	}
	observed := make(map[string]*jsonx.Object)
	err = module.Setup(ctx, object("names", shared.HostServerModuleSpecifiers, "packages", shared.HostCompatTable.Field("packages"), "record", func(o *jsonx.Object) { observed[str(o.Field("spec"))] = asObject(o.Field("data")) }))
	if err != nil {
		t.Fatal(err)
	}
	testvec.RunFile(t, "../../app/testdata/vectors/HOST_SERVER_IMPORT.json", testvec.Options{}, func(c *testvec.Case) {
		spec := testvec.Arg[string](c, 0)
		if _, err := ServerImport(spec); err != nil {
			c.CheckError(err)
			return
		}
		got := observed[spec]
		want := asObject(c.Raw.Field("result"))
		if extra := array(got, "compatOnly"); extra.Len() > array(want, "compatOnly").Len() {
			c.Logf("exports with a compatibility hash only: %v", stringsOf(extra))
		}
		for _, key := range []string{"ordinary", "frozen", "stable", "compatOnly", "exports"} {
			c.Diff(key, want.Field(key), got.Field(key))
		}
	})
}
