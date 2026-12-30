package transfer

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/cptest"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	custom "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom/controlplane"
)

func TestExportSerializerTurn(t *testing.T) {
	for _, tc := range []struct{ name, second, want string }{
		{"same kind", "first", `[{"id":"a","proxy_fallback_list":[],"config":{"name":"a"}},{"id":"b","proxy_fallback_list":[],"config":{"name":"b"}}]`},
		{"shared realm", "second", `[{"id":"a","proxy_fallback_list":[]},{"id":"b","proxy_fallback_list":[],"config":{"name":"b"}}]`},
		{"before encoding", "late", `[{"id":"a","proxy_fallback_list":[]},{"id":"b","proxy_fallback_list":[]}]`},
		{"throw", "broken", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			mod, err := host.LoadServerModule(ctx, "file:///export-turn.mjs", plugins.LoadOptions{HostImport: host.ServerImport, Source: `export default () => {
				let ticks=0, encoded=0, ready=false;
				const registration=kind=>({
					kind,runtime:{pipelines:{},defaultOptions:{}},serializeBlueprint(base){return base},
					serializeFull(base,u){
						if(kind==="broken")throw Error("broken serializer");
						const row={id:u.id,proxy_fallback_list:[],config:{name:u.id},toJSON(){encoded++;return this}};
						if(++ticks===1)Promise.resolve().then(()=>{ready=true;if(ticks===1)delete row.config});
						if(kind==="second"&&!ready)delete row.config;
						if(kind==="late")Promise.resolve().then(()=>delete row.config);
						return row
					}
				});
				return {setup(){},first:registration("first"),second:registration("second"),
					late:registration("late"),broken:registration("broken"),get encoded(){return encoded}}
			}`})
			if err != nil {
				t.Fatal(err)
			}
			module := mod.(*host.Module)
			registry := exportRegistry(t, module, "first", "second", "late", "broken")
			stored := []*repo.StoredUpstream{
				{UpstreamRecord: shared.UpstreamRecord{ID: "a", Kind: "first"}},
				{UpstreamRecord: shared.UpstreamRecord{ID: "b", Kind: tc.second}},
			}
			rows, err := (Deps{Registry: registry}).serializeExportRows(ctx, stored, nil, true)
			if tc.second == "broken" {
				if err == nil || err.Error() != "broken serializer" {
					t.Fatalf("serializer error = %v", err)
				}
				if count, err := module.Value(ctx, "encoded"); err != nil || count != j.Int(0) {
					t.Fatalf("toJSON calls = %v, err = %v", count, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := j.Encode(j.NewArray(rows...))
			if err != nil || string(got) != tc.want {
				t.Fatalf("export = %s, err = %v, want %s", got, err, tc.want)
			}
		})
	}
}

func exportRegistry(t *testing.T, module *host.Module, kinds ...string) cp.Registry {
	t.Helper()
	regs := []*cp.Registration{custom.Registration}
	for _, kind := range kinds {
		raw, err := module.Value(t.Context(), kind)
		if err != nil {
			t.Fatal(err)
		}
		reg, err := host.Registration(raw.(*j.Object))
		if err != nil {
			t.Fatal(err)
		}
		regs = append(regs, reg)
	}
	registry, err := cp.NewRegistry(regs...)
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

func TestExportKindOrder(t *testing.T) {
	for _, tc := range []struct {
		name, second, fail, wantErr string
	}{
		{"interleaved", "second", "", ""},
		{"first failing kind", "second", "bc", "fail-c"},
		{"before invalid custom", "custom", "a", "fail-a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			mod, err := host.LoadServerModule(ctx, "file:///export-order.mjs", plugins.LoadOptions{HostImport: host.ServerImport, Source: `export default () => {
				let calls="", encoded="";
				const registration=kind=>({
					kind,runtime:{pipelines:{},defaultOptions:{}},serializeBlueprint(base){return base},
					serializeFull(base,u){
						calls+=u.id;
						if(u.config.fail)throw Error("fail-"+u.id);
						const row={id:u.id,config:{name:u.id},toJSON(key){encoded+=key;return this}};
						if(u.id==="c"&&calls.includes("b"))delete row.config;
						if(u.id==="b")Promise.resolve().then(()=>row.config.name="ready");
						return row
					}
				});
				return {setup(){},first:registration("first"),second:registration("second"),
					get calls(){return calls},get encoded(){return encoded}}
			}`})
			if err != nil {
				t.Fatal(err)
			}
			module := mod.(*host.Module)
			d := Deps{Registry: exportRegistry(t, module, "first", "second")}
			var stored []*repo.StoredUpstream
			for i, kind := range []string{"first", tc.second, "first"} {
				id := "abc"[i : i+1]
				config := j.NewObject(j.M("fail", strings.Contains(tc.fail, id)))
				stored = append(stored, &repo.StoredUpstream{UpstreamRecord: shared.UpstreamRecord{ID: id, Kind: kind, Config: config}})
			}
			var leases string
			d.WithUpstreamKind = func(ctx context.Context, kind string, run func(context.Context) error) error {
				err := run(ctx)
				calls, readErr := module.Value(ctx, "calls")
				if readErr != nil {
					t.Fatal(readErr)
				}
				leases += kind + "=" + calls.(string) + " "
				return err
			}
			rows, err := d.serializeExportRows(ctx, stored, nil, true)
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("serializer error = %v, want %s", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if leases != "first=ac second=acb " {
				t.Errorf("serializer calls at lease exit = %q", leases)
			}
			if encoded, err := module.Value(ctx, "encoded"); err != nil || encoded != "012" {
				t.Errorf("toJSON keys = %v, err = %v", encoded, err)
			}
			const want = `[{"id":"a","config":{"name":"a"}},{"id":"b","config":{"name":"ready"}},{"id":"c","config":{"name":"c"}}]`
			got, err := j.Encode(j.NewArray(rows...))
			if err != nil || string(got) != want {
				t.Fatalf("export = %s, err = %v, want %s", got, err, want)
			}
		})
	}
}

func TestExportPromiseOrder(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kinds []string
		want  string
	}{
		{"one", []string{"a"}, "[[0,2]]"},
		{"three", []string{"a", "b", "c"}, "[[0,6],[2,6],[4,6]]"},
		{"interleaved", []string{"a", "b", "a"}, "[[0,4],[2,4],[0,4]]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			mod, err := host.LoadServerModule(ctx, "file:///export-promises.mjs", plugins.LoadOptions{HostImport: host.ServerImport, Source: `export default () => {
				let count=0;
				const registration=kind=>({kind,runtime:{pipelines:{},defaultOptions:{}},serializeBlueprint(base){return base},
					serializeFull(base,u){
						if(u.id==="0"){
							let p=Promise.resolve();
							for(let i=0;i<10;i++)p=p.then(()=>count++);
						}
						const before=count;
						return {toJSON(){return [before,count]}}
					}
				});
				return {setup(){},a:registration("a"),b:registration("b"),c:registration("c")}
			}`})
			if err != nil {
				t.Fatal(err)
			}
			d := Deps{Registry: exportRegistry(t, mod.(*host.Module), "a", "b", "c")}
			var stored []*repo.StoredUpstream
			for i, kind := range tc.kinds {
				stored = append(stored, &repo.StoredUpstream{UpstreamRecord: shared.UpstreamRecord{Kind: kind, ID: "012"[i : i+1]}})
			}
			rows, err := d.serializeExportRows(ctx, stored, nil, true)
			if err != nil {
				t.Fatal(err)
			}
			got, err := j.Encode(j.NewArray(rows...))
			if err != nil || string(got) != tc.want {
				t.Fatalf("got %s, err %v, want %s", got, err, tc.want)
			}
		})
	}
}

func TestExportConfigAtEncoding(t *testing.T) {
	for _, mode := range []string{"eager", "lazy"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			mod, err := host.LoadServerModule(ctx, "file:///export-config.mjs", plugins.LoadOptions{HostImport: host.ServerImport, Source: `export default () => ({
				setup(){},
				demo:{kind:"demo",runtime:{pipelines:{},defaultOptions:{}},serializeBlueprint(base){return base},
					serializeFull(base,u){
						const row={id:u.id,config:{name:u.id}};
						let p=Promise.resolve().then(()=>{});
						if(u.id==="late")p=p.then(()=>{});
						p.then(()=>{delete row.config});
						return row
					}
				}
			})`})
			if err != nil {
				t.Fatal(err)
			}
			d := Deps{
				Registry: exportRegistry(t, mod.(*host.Module), "demo"), EagerPlugins: mode == "eager",
				WithUpstreamKind: func(ctx context.Context, _ string, run func(context.Context) error) error { return run(ctx) },
			}
			stored := []*repo.StoredUpstream{
				{UpstreamRecord: shared.UpstreamRecord{ID: "early", Kind: "demo"}},
				{UpstreamRecord: shared.UpstreamRecord{ID: "late", Kind: "demo"}},
			}
			rows, err := d.serializeExportRows(ctx, stored, nil, true)
			if err != nil {
				t.Fatal(err)
			}
			got, err := j.Encode(j.NewArray(rows...))
			const want = `[{"id":"early"},{"id":"late","config":{"name":"late"}}]`
			if err != nil || string(got) != want {
				t.Fatalf("got %s, err %v, want %s", got, err, want)
			}
		})
	}
}

func TestExportSearchConfigErrorBeforeEncoding(t *testing.T) {
	ctx := t.Context()
	s := cptest.New(&testvec.Case{TB: t, Raw: j.NewObject(j.M("bare", true))})
	if _, err := s.DB.Exec("UPDATE search_config SET backend='bad'"); err != nil {
		t.Fatal(err)
	}
	const stamp = "2026-01-01T00:00:00.000Z"
	db := repo.New(s.DB, repo.Options{})
	_, err := db.Upstreams.Insert(ctx, repo.UpstreamInsertion{Upstream: shared.UpstreamRecord{
		ID: "u", Name: "example", Kind: "demo", CreatedAt: stamp, UpdatedAt: stamp, Config: j.NewObject(), OptionOverrides: j.NewObject(),
	}})
	if err != nil {
		t.Fatal(err)
	}
	mod, err := host.LoadServerModule(ctx, "file:///export-invalid-search.mjs", plugins.LoadOptions{HostImport: host.ServerImport, Source: `export default () => {
		let trace="";
		return {setup(){},get trace(){return trace},
			demo:{kind:"demo",runtime:{pipelines:{},defaultOptions:{}},serializeBlueprint(base){return base},
				serializeFull(){
					trace+="serialize";
					return {toJSON(){trace+="encode";throw Error("encode")}}
				}
			}
		}
	}`})
	if err != nil {
		t.Fatal(err)
	}
	module := mod.(*host.Module)
	d := Deps{Repo: db, Registry: exportRegistry(t, module, "demo"), Now: s.Now}
	err = d.exportData(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "GET", "/api/export", nil), j.NewObject())
	if err == nil || !strings.Contains(err.Error(), "search config backend") {
		t.Errorf("got %v, want backend validation error", err)
	}
	if trace, err := module.Value(ctx, "trace"); err != nil || trace != "serialize" {
		t.Fatalf("trace=%v err=%v", trace, err)
	}
}
