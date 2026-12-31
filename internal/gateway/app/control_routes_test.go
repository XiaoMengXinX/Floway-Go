package app

import (
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestControlRoutesDriver(t *testing.T) {
	ctx := t.Context()
	driver := NewControlRoutesDriver()
	routes := j.NewObject(j.M("auth", "authenticated"))
	declared := j.NewObject(j.M("contributions", j.NewObject(j.M("controlRoutes", routes))))
	empty := j.NewObject()
	entries := []plugins.ManifestEntry{{ID: "demo", Manifest: declared}, {ID: "unrelated", Manifest: declared}, {ID: "other", Manifest: empty}}
	for _, tc := range []struct {
		requirements plugins.Requirements
		want         []string
	}{
		{nil, nil},
		{plugins.Requirements{"controlRoutes": {"*"}}, nil},
		{plugins.Requirements{"controlRoutes": {"demo", "other", "demo"}}, []string{"demo"}},
	} {
		ids, err := driver.ResolveMatchingPluginIDs(ctx, entries, plugins.Repository{}, tc.requirements)
		if err != nil || !slices.Equal(ids, tc.want) {
			t.Fatalf("matched %v, %v", ids, err)
		}
	}
	setup := func(name string, manifest *j.Object, source string) (plugins.ContributionSetupSession, error) {
		t.Helper()
		session, err := driver.CreateSetupSession("demo", manifest)
		if err != nil {
			t.Fatal(err)
		}
		args := j.NewObject(j.M("pluginId", "demo"))
		if err = session.AttachContext(args); err != nil {
			t.Fatal(err)
		}
		module, err := host.LoadServerModule(ctx, "file:///control-driver/"+name+".mjs", plugins.LoadOptions{PluginID: "demo", HostImport: host.ServerImport, Source: `export default h=>({setup({registerControlRoutes:register}){const {Hono}=h("hono");` + source + `}})`})
		if err != nil {
			t.Fatal(err)
		}
		return session, module.Setup(ctx, args)
	}
	for _, tc := range []struct {
		name         string
		manifest     *j.Object
		source, want string
	}{
		{"undeclared", empty, "register(null)", `Plugin "demo" called registerControlRoutes() without declaring contributions.controlRoutes in manifest.json.`},
		{"invalid", declared, "register({})", `Plugin "demo" registerControlRoutes() expects a Hono instance.`},
		{"duplicate", declared, "register(new Hono());register(null)", `Plugin "demo" called registerControlRoutes() more than once during setup().`},
	} {
		_, err := setup(tc.name, tc.manifest, tc.source)
		if err == nil || err.Error() != tc.want {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
	shaped, err := setup("shaped", declared, `register({fetch(){},routes:[]})`)
	if err != nil {
		t.Fatal(err)
	}
	if result, err := shaped.Preflight(); err != nil || !result.HasActiveContributions {
		t.Fatalf("%+v, %v", result, err)
	}
	missing, err := setup("missing", declared, "")
	if err != nil {
		t.Fatal(err)
	}
	result, err := missing.Preflight()
	if err != nil || !result.HasErrors || result.Diagnostics.Len() != 1 {
		t.Fatalf("%+v, %v", result, err)
	}
	diagnostic := result.Diagnostics.At(0).(*j.Object)
	if diagnostic.Field("code") != "SETUP_THROW" || diagnostic.Field("detail") != "controlRoutes" || diagnostic.Field("message") != `Plugin "demo" declared contributions.controlRoutes in manifest.json but did not call registerControlRoutes() during setup().` {
		t.Fatal(diagnostic)
	}
	live, err := setup("registered", declared, `try{register(null)}catch(e){register(new Hono())}`)
	if err != nil {
		t.Fatal(err)
	}
	if result, err = live.Preflight(); err != nil || !result.HasActiveContributions || result.HasErrors {
		t.Fatalf("%+v, %v", result, err)
	}
	if _, prepare := driver.LookupControlRoutes("demo"); prepare != nil {
		t.Fatal("preflight published routes")
	}
	if _, err = live.Activate(); err != nil {
		t.Fatal(err)
	}
	if result, err = live.Activate(); err != nil || result.OverlayChanged {
		t.Fatalf("reactivated %+v, %v", result, err)
	}
	remove, err := setup("remove", empty, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = remove.Preflight(); err != nil {
		t.Fatal(err)
	}
	if policy, prepare := driver.LookupControlRoutes("demo"); policy != "authenticated" || prepare == nil {
		t.Fatalf("active policy %q", policy)
	}
	if _, err = remove.Activate(); err != nil {
		t.Fatal(err)
	}
	if _, prepare := driver.LookupControlRoutes("demo"); prepare != nil {
		t.Fatal("removed routes are still active")
	}
}
