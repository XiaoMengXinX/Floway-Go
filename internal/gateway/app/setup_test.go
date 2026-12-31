package app

import (
	"context"
	"errors"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

// Each factory invocation closes over one registration, including the reference
// retained by registerUpstream. Probe the staged receiver through its Go adapter.
const driverFactory = `
export default load => {
  const {z} = load("zod");
  const {Hono} = load("hono");
  const log = [], pending = [];
  let reg, mode, register, extra;
  return {
    log,
    get registration() { return reg },
    configure(scenario, kind, graph) {
      mode = scenario;
      const runtime = {
        kind, catalogMode: "local-manual", defaultOptions: {}, pipelines: {},
        async getModels() { return [] }
      };
      reg = {
        kind, runtime, createBodyFields: {config: z.string()},
        normalizeConfig() {
          return {
            cloned: this !== reg && this.runtime !== runtime,
            shared: this.createBodyFields === reg.createBodyFields
          };
        },
        serializeRedacted() {},
        serializeFull() {},
        serializeBlueprint(base) {
          log.push(["blueprint", this === reg, base.option_defaults === runtime.defaultOptions]);
          if (mode === "blueprint-null") return null;
          if (mode === "blueprint-kind") return {kind: "wrong"};
          if (mode === "blueprint-throws") throw "oops";
          if (mode === "blueprint-pipelines") this.runtime.pipelines = {bogus: null};
          if (mode === "blueprint-array") {
            const blueprint = [];
            blueprint.kind = kind;
            return blueprint;
          }
          if (mode === "append") register(extra);
          return {kind};
        },
        createRoutes(deps) {
          log.push(["routes", this === undefined, Object.keys(deps)]);
          if (mode === "route-throws") throw new Error("bad routes");
          if (mode === "route-hidden-fetch") return Object.defineProperty({}, "fetch", {value() {}});
          if (mode === "route-null") return null;
          if (mode === "route-object") return {fetch() {}};
          if (mode === "route-deps") {
            for (const key of ["fullUpstreamActionError", "saveUpstream"]) {
              pending.push(deps[key]().catch(({name,message}) => ({name,message})));
            }
          }
          return new Hono();
        }
      };
      switch (mode) {
        case "remote": case "hybrid": runtime.catalogMode = mode; break;
        case "empty-kind": reg.kind = ""; break;
        case "null": reg = null; break;
        case "runtime": reg.runtime = null; break;
        case "kind": runtime.kind = "y"; break;
        case "catalog": runtime.catalogMode = "other"; break;
        case "pipelines": runtime.pipelines = []; break;
        case "defaults": runtime.defaultOptions = []; break;
        case "fields": reg.createBodyFields = []; break;
        case "schema": reg.createBodyFields.config = 42; break;
        case "getModels": delete runtime.getModels; break;
        case "normalizeConfig": case "serializeRedacted": case "serializeFull": case "serializeBlueprint":
          delete reg[mode]; break;
        case "unknown": runtime.pipelines.toString = graph; break;
        case "undefined": runtime.pipelines.other = undefined; break;
        case "mixed": runtime.pipelines = {other: {}, openaiEmbeddings: graph, rerank: null}; break;
        case "bad-edge": runtime.pipelines.openaiEmbeddings = graph; break;
        case "getter": Object.defineProperty(reg, "unused", {enumerable: true, get() { throw new Error("unused"); }}); break;
      }
      if (mode === "class") {
        class Registration { constructor() { Object.assign(this, reg); } }
        reg = new Registration();
      }
      if (mode === "append") {
        extra = {
          kind: "extra",
          runtime: {kind: "extra", catalogMode: "local-manual", defaultOptions: {}, pipelines: {}, async getModels() { return [] }},
          createBodyFields: {config: z.string()},
          normalizeConfig() {}, serializeRedacted() {}, serializeFull() {}, serializeBlueprint() { return {kind: "extra"} }
        };
      }
    },
    setup(ctx) {
      this.keys = Object.keys(ctx);
      register = value => {
        if (ctx.registerUpstream(value) !== undefined) throw Error("unexpected registration result");
      };
      if (["nothing","replace","late","duplicate-declared"].includes(mode)) return;
      if (mode === "bad-then-good") register({kind: reg.kind});
      register(reg);
      if (mode === "duplicate") register(reg);
    },
    afterPreflight() {
      if (mode === "late") register(reg);
      if (mode === "mutation") reg.runtime.kind = "y";
    },
    errors() { return Promise.all(pending) }
  };
}`

func driverEdgePipeline() *pipeline.Pipeline {
	extra := pipeline.NewKey[any]("extra")
	last := pipeline.MustTerminal(pipeline.TerminalDef{
		Name: "last", Request: pipeline.Spec{extra.Required()}, Response: core.OperationResponseSpec,
		Execute: func(context.Context, pipeline.Record, *pipeline.StageScope) (pipeline.Record, error) {
			return pipeline.Record{}, errors.New("unexpected execution during pipeline validation")
		},
	})
	return pipeline.MustCompose(pipeline.PipelineDef{
		Name: "edge", Spaces: []*pipeline.Space{core.UpstreamSpace, core.OpenAIEmbeddings.Space()},
		Request: core.UpstreamRequest.With(extra.Required()), Response: core.OperationResponseSpec, Stages: []pipeline.Stage{last},
	})
}

type driverModule struct {
	*host.Module
	t testing.TB
}

func (m driverModule) get(name string) any {
	m.t.Helper()
	value, err := m.Value(m.t.Context(), name)
	if err != nil {
		m.t.Fatal(err)
	}
	return value
}

func (m driverModule) call(name string, args ...any) any {
	m.t.Helper()
	result, err := host.Call(m.t.Context(), m.get(name), m.Reference, args...)
	if err != nil {
		m.t.Fatal(err)
	}
	return result
}

func loadDriverModule(t testing.TB, mode, kind string) driverModule {
	t.Helper()
	plugin, err := host.LoadServerModule(t.Context(), "file:///app-driver/setup.mjs", plugins.LoadOptions{
		PluginID: "p", Source: driverFactory, HostImport: host.ServerImport,
	})
	if err != nil {
		t.Fatal(err)
	}
	m := driverModule{plugin.(*host.Module), t}
	var graph any
	switch mode {
	case "bad-edge":
		graph = driverEdgePipeline()
	case "unknown", "mixed":
		azure, err := core.Registry.Get("azure")
		if err != nil {
			t.Fatal(err)
		}
		graph = azure.Pipelines[core.OpenAIEmbeddings]
	}
	m.call("configure", mode, kind, graph)
	return m
}

func driverManifest(mode, kind string) *j.Object {
	kinds := []string{kind}
	switch mode {
	case "nothing":
		kinds = nil
	case "undeclared":
		kinds = []string{"y"}
	case "missing":
		kinds = append(kinds, "y")
	case "append":
		kinds = []string{kind, "extra"}
	case "duplicate-declared":
		kinds = []string{kind, kind}
	}
	declarations := j.NewArray()
	for _, k := range kinds {
		item := j.NewObject(j.M("kind", k), j.M("displayName", k))
		if mode == "unknown-builtin" {
			item.Set("overridesBuiltin", true)
		}
		declarations.Append(item)
	}
	return j.NewObject(j.M("id", "p"), j.M("contributions", j.NewObject(j.M("upstreams", declarations))))
}

func driverSessionResult(r plugins.SessionResult) *j.Object {
	return j.NewObject(
		j.M("hasDeclaredContributions", r.HasDeclaredContributions),
		j.M("hasActiveContributions", r.HasActiveContributions),
		j.M("hasErrors", r.HasErrors),
		j.M("overlayChanged", r.OverlayChanged),
		j.M("diagnostics", r.Diagnostics),
	)
}

func driverState(registry cp.Registry, kind string) *j.Array {
	owner := func(id string, ok bool) any {
		if !ok {
			return nil
		}
		return id
	}
	return j.NewArray(owner(core.Registry.PluginOwner(kind)), owner(registry.PluginOwner(kind)), core.Registry.Has(kind), registry.Has(kind))
}

func driverShape(t testing.TB, registry cp.Registry, kind string) *j.Object {
	t.Helper()
	r, ok := registry.Find(kind)
	if !ok {
		return nil
	}
	rt, err := core.Registry.Get(kind)
	if err != nil {
		t.Fatal(err)
	}
	probe, err := r.NormalizeConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	identity := probe.(*j.Object)
	routes := "undefined"
	if r.CreateRoutes != nil {
		routes = "function"
	}
	ops := j.NewArray()
	for op, p := range r.Runtime.Pipelines {
		ops.Append(string(op))
		if op == core.OpenAIEmbeddings {
			azure, err := core.Registry.Get("azure")
			if err != nil {
				t.Fatal(err)
			}
			if p == nil || p != azure.Pipelines[op] {
				t.Error("staged pipeline lost its Azure reference")
			}
		}
	}
	return j.NewObject(j.M("routes", routes), j.M("ops", ops), j.M("sameRuntime", r.Runtime == rt), j.M("cloned", identity.Field("cloned")), j.M("shared", identity.Field("shared")))
}

// The plane caches graphs compiled from the global registry. Keep the original
// registry (including listeners and overlays) intact and discard test snapshots.
func driverRegistries(t testing.TB, plane *dataplane.DataPlane) cp.Registry {
	t.Helper()
	control, err := cp.NewRegistry(BuiltinUpstreamRegistrations...)
	if err != nil {
		t.Fatal(err)
	}
	isolated := shared.NewLayeredRegistry[*core.Registration]("Upstream", "upstreamRegistry")
	for _, reg := range BuiltinUpstreamRegistrations {
		if err := isolated.RegisterBuiltin(reg.Runtime); err != nil {
			t.Fatal(err)
		}
	}
	previous := core.Registry
	core.Registry = isolated
	plane.ResetCompiledDataPlaneForTesting()
	t.Cleanup(func() {
		core.Registry = previous
		plane.ResetCompiledDataPlaneForTesting()
	})
	return control
}

func seedDriverOverlay(t testing.TB, mode string, registry cp.Registry, m driverModule) {
	t.Helper()
	reg, err := host.Registration(m.get("registration").(*j.Object))
	if err != nil {
		t.Fatal(err)
	}
	owner := "q"
	if mode == "replace" {
		owner = "p"
		if _, err := registry.SetPluginOverlay(owner, []*cp.Registration{reg}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := core.Registry.SetPluginOverlay(owner, []*core.Registration{reg.Runtime}); err != nil {
		t.Fatal(err)
	}
}

func TestUpstreamPluginDriverSetup(t *testing.T) {
	testvec.RunFile(t, driverVectors+"createSetupSession.json", testvec.Options{}, func(c *testvec.Case) {
		mode := testvec.Arg[string](c, 0)
		kind := "x"
		if mode == "override" {
			kind = "custom"
		}
		plane := dataplane.New()
		registry := driverRegistries(c, plane)
		driver := NewUpstreamPluginDriver(registry, plane)
		m := loadDriverModule(c, mode, kind)
		if mode == "conflict" || mode == "replace" {
			seedDriverOverlay(c, mode, registry, m)
		}

		session, err := driver.CreateSetupSession("p", driverManifest(mode, kind))
		if err != nil {
			c.Fatal(err)
		}
		ctx := j.NewObject(j.M("pluginId", "p"))
		if err := session.AttachContext(ctx); err != nil {
			c.Fatal(err)
		}
		if err := m.Setup(c.Context(), ctx); err != nil {
			c.Fatal(err)
		}
		pre, err := session.Preflight()
		if err != nil {
			c.Fatal(err)
		}
		before := driverState(registry, kind)
		m.call("afterPreflight")
		activated, err := session.Activate()
		if err != nil {
			c.Fatal(err)
		}
		during := driverState(registry, kind)
		shape := driverShape(c, registry, kind)
		old, err := plane.GetCompiledDataPlane()
		if err != nil {
			c.Fatal(err)
		}
		if err := driver.CommitChanges(); err != nil {
			c.Fatal(err)
		}
		current, err := plane.GetCompiledDataPlane()
		if err != nil {
			c.Fatal(err)
		}
		off := j.NewArray()
		for range 2 {
			changed, err := driver.Deactivate("p")
			if err != nil {
				c.Fatal(err)
			}
			off.Append(changed)
		}
		c.Check(j.NewObject(
			j.M("keys", m.get("keys")), j.M("pre", driverSessionResult(pre)), j.M("before", before),
			j.M("activated", driverSessionResult(activated)), j.M("during", during), j.M("shape", shape),
			j.M("log", m.get("log")), j.M("errors", m.call("errors")), j.M("swapped", old != current),
			j.M("off", off), j.M("after", driverState(registry, kind)),
		), nil)
	})
}

func driverSession(t *testing.T, mode, kind string) (driverModule, *UpstreamPluginDriver, cp.Registry, plugins.ContributionSetupSession) {
	t.Helper()
	plane := dataplane.New()
	registry := driverRegistries(t, plane)
	driver := NewUpstreamPluginDriver(registry, plane)
	m := loadDriverModule(t, mode, kind)
	session, err := driver.CreateSetupSession("p", driverManifest(mode, kind))
	if err != nil {
		t.Fatal(err)
	}
	ctx := j.NewObject(j.M("pluginId", "p"))
	if err := session.AttachContext(ctx); err != nil {
		t.Fatal(err)
	}
	if err := m.Setup(t.Context(), ctx); err != nil {
		t.Fatal(err)
	}
	return m, driver, registry, session
}

func TestUpstreamPluginDriverStaging(t *testing.T) {
	t.Run("non-enumerable fetch", func(t *testing.T) {
		_, _, _, session := driverSession(t, "route-hidden-fetch", "demo")
		result, err := session.Activate()
		if err != nil || result.HasErrors || !result.HasActiveContributions {
			t.Fatalf("activation: %+v, %v", result, err)
		}
	})
	t.Run("blueprint pipelines", func(t *testing.T) {
		_, _, registry, session := driverSession(t, "blueprint-pipelines", "demo")
		result, err := session.Activate()
		if err != nil {
			t.Fatal(err)
		}
		if result.HasActiveContributions || !result.HasErrors {
			t.Fatalf("unexpected result %+v", result)
		}
		if result.Diagnostics.Len() != 1 {
			t.Fatalf("diagnostics %d", result.Diagnostics.Len())
		}
		diagnostic, _ := result.Diagnostics.At(0).(*j.Object)
		if diagnostic.Field("code") != "CONTRIBUTION_ACTIVATION_FAILED" || diagnostic.Field("detail") != "bogus" {
			t.Fatal(diagnostic)
		}
		if core.Registry.Has("demo") || registry.Has("demo") {
			t.Fatal("invalid pipelines registered")
		}
	})
	t.Run("appended registration", func(t *testing.T) {
		_, _, registry, session := driverSession(t, "append", "demo")
		result, err := session.Activate()
		if err != nil {
			t.Fatal(err)
		}
		if !result.HasActiveContributions || result.HasErrors || result.Diagnostics.Len() != 0 {
			t.Fatalf("unexpected result %+v", result)
		}
		if !registry.Has("demo") || !registry.Has("extra") || !core.Registry.Has("demo") || !core.Registry.Has("extra") {
			t.Fatal("missing appended registration")
		}
	})
	t.Run("class registration", func(t *testing.T) {
		_, _, registry, session := driverSession(t, "class", "demo")
		result, err := session.Activate()
		if err != nil {
			t.Fatal(err)
		}
		if !result.HasActiveContributions || result.HasErrors || result.Diagnostics.Len() != 0 {
			t.Fatalf("unexpected result %+v", result)
		}
		if !registry.Has("demo") || !core.Registry.Has("demo") {
			t.Fatal("class registration not activated")
		}
	})
	t.Run("blueprint array", func(t *testing.T) {
		_, _, registry, session := driverSession(t, "blueprint-array", "demo")
		result, err := session.Activate()
		if err != nil {
			t.Fatal(err)
		}
		if !result.HasActiveContributions || result.HasErrors || result.Diagnostics.Len() != 0 {
			t.Fatalf("unexpected result %+v", result)
		}
		if !registry.Has("demo") {
			t.Fatal("array blueprint registration not activated")
		}
	})
	t.Run("getter timing", func(t *testing.T) {
		_, _, registry, session := driverSession(t, "getter", "demo")
		_, err := session.Activate()
		if err == nil || err.Error() != "unused" {
			t.Fatalf("expected staging error, got %v", err)
		}
		if registry.Has("demo") {
			t.Fatal("failed staging registered kind")
		}
	})
	t.Run("unknown builtin", func(t *testing.T) {
		_, _, registry, session := driverSession(t, "unknown-builtin", "nope")
		for _, run := range []func() (plugins.SessionResult, error){session.Preflight, session.Activate} {
			result, err := run()
			if err != nil || result.HasActiveContributions || !result.HasErrors || result.Diagnostics.Len() != 1 || registry.Has("nope") || core.Registry.Has("nope") {
				t.Fatalf("unexpected activation %+v %v", result, err)
			}
			for _, d := range result.Diagnostics.All() {
				diag := d.(*j.Object)
				if diag.Field("code") != "CONTRIBUTION_ACTIVATION_FAILED" || diag.Field("detail") != "nope" {
					t.Fatal(diag)
				}
			}
		}
	})
	t.Run("duplicate declarations", func(t *testing.T) {
		_, _, _, session := driverSession(t, "duplicate-declared", "demo")
		result, err := session.Preflight()
		if err != nil {
			t.Fatal(err)
		}
		if !result.HasDeclaredContributions || result.HasActiveContributions || !result.HasErrors {
			t.Fatalf("unexpected result %+v", result)
		}
		if result.Diagnostics.Len() != 2 {
			t.Fatalf("diagnostics %d", result.Diagnostics.Len())
		}
		for _, item := range result.Diagnostics.All() {
			diagnostic := item.(*j.Object)
			if diagnostic.Field("code") != "SETUP_THROW" || diagnostic.Field("detail") != "demo" {
				t.Fatal(diagnostic)
			}
		}
	})
}
