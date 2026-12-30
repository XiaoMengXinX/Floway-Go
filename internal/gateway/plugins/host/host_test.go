package host

import (
	"context"
	"slices"
	"testing"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func testRealm(t *testing.T) *realm {
	t.Helper()
	r, err := newRealm()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.close(); err != nil {
			t.Error(err)
		}
	})
	return r
}
func TestHostImport(t *testing.T) {
	t.Parallel()
	r := testRealm(t)
	ctx := t.Context()
	const dir = "../shared/testdata/vectors/"
	value := object("x", num(1), "f", callback(func(context.Context, []any) (any, error) { return nil, nil }))
	frozen := FreezeHostModules(object("m", value))
	resolve := CreateHostImport(frozen)
	testvec.RunFile(t, dir+"freezeHostModules.json", testvec.Options{}, func(c *testvec.Case) {
		m, _ := resolve("m")
		other, _ := resolve("m")
		copy := m.(*Namespace).exports
		v, err := r.run(ctx, "evaluate", "(m=>Object.isFrozen(m))")
		if err != nil {
			c.Fatal(err)
		}
		isFrozen, err := Call(ctx, &Function{v.(*Reference)}, nil, m)
		if err != nil {
			c.Fatal(err)
		}
		vSource, err := Call(ctx, &Function{v.(*Reference)}, nil, value)
		c.Check(object("outerFrozen", frozen.namespaces["m"] == m, "moduleFrozen", isFrozen, "sameModule", copy == value, "sameValue", copy.Field("x") == value.Field("x"), "sourceFrozen", vSource, "sameOnEachImport", m == other), err)
	})
	testvec.RunFile(t, dir+"createHostImport.json", testvec.Options{Parallel: true}, func(c *testvec.Case) {
		m, err := resolve(testvec.Arg[string](c, 0))
		if err != nil {
			c.CheckError(err)
			return
		}
		c.Check(m.(*Namespace).exports.Keys(), nil)
	})
	testvec.RunFile(t, dir+"instantiatePluginFactory.json", testvec.Options{Parallel: true}, func(c *testvec.Case) {
		args, _ := c.Raw.Array("args")
		mod, err := r.run(ctx, "evaluate", args.At(0).(*jsonx.Object).Field("$js"))
		if err != nil {
			c.Fatal(err)
		}
		m, err := InstantiatePluginFactory(ctx, "server", "acme.demo", mod, resolve)
		if thrown, ok := err.(*pipeline.Thrown); ok {
			c.Diff("thrown", c.WantError().Raw.Field("thrown"), thrown.Value)
			return
		}
		if err != nil {
			c.CheckError(err)
			return
		}
		probe := "m=>({setup:typeof m.setup,...('seen' in m?{seen:m.seen}:{})"
		if o, _ := c.Raw.Object("result"); o.Has("receiver") {
			probe += ",receiver:m.setup()===m"
		}
		v, err := r.run(ctx, "inspect", m.Reference, probe+"})")
		c.Check(v, err)
	})
}

func TestHostImportAcrossFactories(t *testing.T) {
	r := testRealm(t)
	ctx := t.Context()
	opts := plugins.LoadOptions{PluginID: "demo", HostImport: ServerImport, Source: `
let previous;
export default resolve=>{
 const same=previous===resolve;
 previous=resolve;
 return {setup(){
  const m=resolve("hono");
  if(Reflect.set(m,"added",1)||Reflect.deleteProperty(m,"Hono"))throw Error("mutable namespace");
  if(resolve({toString(){return "hono"}})!==m)throw Error("different namespace");
  let n=0;
  if(resolve({toString(){return ++n===1?"hono":"missing"}})!==undefined||n!==2)throw Error("key conversion");
  try{m.toString=1;throw Error("mutable prototype property")}
  catch(e){if(e.message!=="Cannot add property toString, object is not extensible")throw e}
  try{resolve(Symbol("x"));throw Error("accepted symbol")}
  catch(e){if(!(e instanceof TypeError)||e.message!=="Cannot convert a Symbol value to a string")throw e}
  return same
 }}
}`}
	for _, want := range []bool{false, true} {
		m, err := r.load(ctx, "file:///identity/index.mjs", opts)
		if err != nil {
			t.Fatal(err)
		}
		got, err := r.run(ctx, "inspect", m.Reference, "m=>m.setup()")
		if err != nil || got != want {
			t.Fatalf("same import = %v, want %v, err = %v", got, want, err)
		}
	}
}

func TestESM(t *testing.T) {
	t.Parallel()
	r := testRealm(t)
	ctx := t.Context()
	opts := plugins.LoadOptions{PluginID: "demo", HostImport: ServerImport, Source: `
 let n=0;
 export default h=>{let i=0;return {async setup(c){await new Promise(ok=>setTimeout(ok,1));c.registerUpstream({n:++n,i:++i})}}}
 `}
	var got []int
	setup := object("registerUpstream", func(v any) { o := v.(*jsonx.Object); got = append(got, integer(o.Field("n")), integer(o.Field("i"))) })
	for range 2 {
		m, err := r.load(ctx, "file:///demo/index.mjs", opts)
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := m.Setup(ctx, setup); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !slices.Equal([]int{1, 1, 2, 2, 3, 1, 4, 2}, got) {
		t.Error(got)
	}
}

func TestImportMetaURL(t *testing.T) {
	t.Parallel()
	r := testRealm(t)
	ctx := t.Context()
	mod, err := r.load(ctx, "file:///x/y.mjs", plugins.LoadOptions{HostImport: ServerImport, Source: `export default h=>({setup(c){c.registerUpstream(import.meta.url)}})`})
	if err != nil {
		t.Fatal(err)
	}
	var got any
	if err := mod.Setup(ctx, object("registerUpstream", func(v any) { got = v })); err != nil {
		t.Fatal(err)
	}
	if got != "file:///x/y.mjs" {
		t.Fatal(got)
	}
}

func TestLiveRegistration(t *testing.T) {
	t.Parallel()
	r := testRealm(t)
	ctx := t.Context()
	mod, err := r.load(ctx, "file:///live/index.mjs", plugins.LoadOptions{HostImport: ServerImport, Source: `export default h=>{
 const {Hono}=h("hono");const reg={kind:"x",runtime:{defaultOptions:{}},serializeBlueprint(base){return {same:this===reg&&base.option_defaults===reg.runtime.defaultOptions}},async delayed(){return new Hono()},createRoutes(d){d.saveUpstream().catch(()=>{});return new Hono()}};
 return {get value(){return reg.kind},setup(c){c.registerUpstream(reg);reg.kind="y"}}
 }`})
	if err != nil {
		t.Fatal(err)
	}
	var raw *jsonx.Object
	if err = mod.Setup(ctx, object("registerUpstream", func(v any) { raw = asObject(v) })); err != nil {
		t.Fatal(err)
	}
	fresh, err := RefreshRegistration(ctx, raw)
	if err != nil || fresh.Field("kind") != "y" {
		t.Fatal(fresh, err)
	}
	if v, e := mod.Value(ctx, "value"); v != "y" || e != nil {
		t.Fatal(v, e)
	}
	rt, _ := fresh.Object("runtime")
	result, err := CallSync(ctx, fresh.Field("serializeBlueprint"), fresh, object("option_defaults", rt.Field("defaultOptions")))
	if err != nil || asObject(result).Field("same") != true {
		t.Fatal(result, err)
	}
	promise, err := CallSync(ctx, fresh.Field("delayed"), jsonx.Undefined)
	if err != nil || HasFetch(promise) {
		t.Fatal(promise, err)
	}
	routes, err := CallSync(ctx, fresh.Field("createRoutes"), jsonx.Undefined, object("saveUpstream", RejectingFunction("reject")))
	if err != nil || !HasFetch(routes) {
		t.Fatal(routes, err)
	}
}

func TestNestedCallback(t *testing.T) {
	t.Parallel()
	r := testRealm(t)
	fn, err := r.run(t.Context(), "evaluate", "call => call(x => x + 1, 41)")
	if err != nil {
		t.Fatal(err)
	}
	got, err := CallSync(t.Context(), &Function{fn.(*Reference)}, nil, callback(func(ctx context.Context, args []any) (any, error) {
		return CallSync(ctx, args[0], jsonx.Undefined, args[1])
	}))
	if err != nil || got != num(42) {
		t.Fatal(got, err)
	}
}

func TestActivationReceivers(t *testing.T) {
	t.Parallel()
	r := testRealm(t)
	mod, err := r.load(t.Context(), "file:///receivers/index.mjs", plugins.LoadOptions{HostImport: ServerImport, Source: `export default ()=>({setup(c){
  const runtime={defaultOptions:{},pipelines:{},n:0,requiresNetworkForModels(){return ++this.n===1}};
  const obj={runtime,n:0,serializeBlueprint(){return {original:this===obj,shared:this.runtime.defaultOptions===runtime.defaultOptions,n:++this.n}}};
  c.registerUpstream(obj)
 }})`})
	if err != nil {
		t.Fatal(err)
	}
	var raw *jsonx.Object
	if err := mod.Setup(t.Context(), object("registerUpstream", func(v any) { raw = asObject(v) })); err != nil {
		t.Fatal(err)
	}
	staged := raw.ShallowCopy()
	staged.Set("runtime", obj(raw, "runtime").ShallowCopy())
	reg, err := Registration(staged)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		result := reg.SerializeBlueprint(object())
		if result.Field("n") != num(i) || result.Field("shared") != true || result.Field("original") != false {
			t.Fatal(result)
		}
		if reg.Runtime.RequiresNetworkForModels(nil) != (i == 1) {
			t.Fatal("runtime receiver changed")
		}
	}
}

func TestProtocolImageBindings(t *testing.T) {
	t.Parallel()
	r := testRealm(t)
	mod, err := r.load(t.Context(), "file:///bindings/index.mjs", plugins.LoadOptions{
		PluginID: "bindings", HostImport: ServerImport,
		Source: `export default resolve=>({
 setup({record}){
  const common=resolve("@floway-dev/protocols/common");
  const json=resolve("@floway-dev/json-shared");
  const seen=[];
  const call=f=>{try{seen.push({ok:f()})}catch(e){seen.push({name:e.name,message:e.message})}};
  call(()=>common.isBase64ImageDataUrl(5));
  call(()=>common.isBase64ImageDataUrl(true));
  call(()=>common.isBase64ImageDataUrl({}));
  call(()=>common.isBase64ImageDataUrl(null));
  call(()=>common.isBase64ImageDataUrl(undefined));
  call(()=>json.matchInlineDataUrlPrefix(5));
  call(()=>json.matchInlineDataUrlPrefix(null));
  seen.push({ok:common.isBase64ImageDataUrl({chunks:[{kind:"inline",text:"data:image/png;base64,"}]})});
  seen.push({ok:json.matchInlineDataUrlPrefix({chunks:[{kind:"inline",text:"data:image/png;base64,"}]})!==null});
  record(seen);
 }
})`,
	})
	if err != nil {
		t.Fatal(err)
	}
	var got any
	if err := mod.Setup(t.Context(), object("record", func(v any) { got = v })); err != nil {
		t.Fatal(err)
	}
	encoded, err := jsonx.Encode(got)
	if err != nil {
		t.Fatal(err)
	}
	const want = `[{"name":"TypeError","message":"Cannot read properties of undefined (reading '0')"},{"name":"TypeError","message":"Cannot read properties of undefined (reading '0')"},{"name":"TypeError","message":"Cannot read properties of undefined (reading '0')"},{"name":"TypeError","message":"Cannot read properties of null (reading 'chunks')"},{"name":"TypeError","message":"Cannot read properties of undefined (reading 'chunks')"},{"name":"TypeError","message":"Cannot read properties of undefined (reading '0')"},{"name":"TypeError","message":"Cannot read properties of null (reading 'chunks')"},{"ok":true},{"ok":true}]`
	if string(encoded) != want {
		t.Errorf("got  %s\nwant %s", encoded, want)
	}
}

func TestFetchObjectTags(t *testing.T) {
	r := testRealm(t)
	fn, err := r.run(t.Context(), "evaluate", `() => {
  const plain = {accept:"application/json"};
  if (plain[Symbol.toStringTag] === Headers.prototype[Symbol.toStringTag]) return false;
  return [new Headers(plain),new Request("https://example.test"),new Response()].every(x=>{
   const d=Object.getOwnPropertyDescriptor(Object.getPrototypeOf(x),Symbol.toStringTag);
   return d?.configurable && !d.enumerable && !d.writable &&
    Object.prototype.toString.call(x)==="[object "+x.constructor.name+"]"
  })
 }`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Call(t.Context(), &Function{fn.(*Reference)}, nil)
	if err != nil || got != true {
		t.Fatalf("Fetch object tags: %v, %v", got, err)
	}
}

func TestNullishModelHooks(t *testing.T) {
	for _, value := range []any{nil, jsonx.Undefined} {
		rt := object("pipelines", object())
		for _, key := range []string{"projectManualModels", "sameRemoteConnection", "optionDefaultsForRecord", "requiresNetworkForModels", "runScheduledTask"} {
			rt.Define(key, value)
		}
		raw := object("runtime", rt)
		for _, key := range []string{"mergeConfigPatch", "validateCreateState", "normalizeImportState", "stateSurvivesConfigChange", "validateManualModels", "projectResponse", "createRoutes"} {
			raw.Define(key, value)
		}
		reg, err := Registration(raw)
		if err != nil {
			t.Fatal(err)
		}
		r := reg.Runtime
		if r.ProjectManualModels != nil || r.SameRemoteConnection != nil || r.OptionDefaultsForRecord != nil || r.RequiresNetworkForModels != nil || reg.CreateRoutes != nil {
			t.Fatalf("unexpected runtime hook for %v", value)
		}
		present := value == nil
		if (r.RunScheduledTask != nil) != present || (reg.MergeConfigPatch != nil) != present || (reg.ValidateCreateState != nil) != present || (reg.NormalizeImportState != nil) != present || (reg.StateSurvivesConfigChange != nil) != present || (reg.ValidateManualModels != nil) != present || (reg.ProjectResponse != nil) != present {
			t.Fatalf("unexpected method presence for %v", value)
		}
		if present {
			if _, err := reg.ProjectResponse(t.Context(), nil, false); err == nil || err.Error() != "registration.projectResponse is not a function" {
				t.Fatalf("null projectResponse: %v", err)
			}
		}
	}
}
