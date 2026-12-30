package host

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestPluginJSONDataHooks(t *testing.T) {
	r := testRealm(t)
	raw, err := r.run(t.Context(), "inspect", nil, `() => {
		let config, headers, state;
		return {kind:"test",runtime:{},
			validateCreateState(){return state=["a","b"]},
			mergeConfigPatch(){return config={headers:headers={a:"s"},tags:["x"],toJSON:"config",level:1}},
			normalizeConfig(u){
				if(u.state!==state||u.config!==config||u.config.headers!==headers)throw Error("identity");
				state.push("c");
				return config
			},
			stateSurvivesConfigChange(_,next){
				if(next.level!==2||next.headers.a!=="new")return false;
				if(next===config&&next.headers===headers)next.tags.push("y");
				return true
			}
		}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := Registration(asObject(raw))
	if err != nil {
		t.Fatal(err)
	}
	u := &shared.UpstreamRecord{}
	u.State, err = reg.ValidateCreateState(nil)
	if err != nil || !jsonx.Equal(u.State, jsonx.NewArray("a", "b")) {
		t.Fatalf("state %T, %v", u.State, err)
	}
	u.Config, err = reg.MergeConfigPatch(u, object())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := reg.NormalizeConfig(u)
	if err != nil || !jsonx.Equal(cfg, u.Config) || !jsonx.Equal(u.State, jsonx.NewArray("a", "b", "c")) {
		t.Fatalf("normalize = %v, %v, state %v", cfg, err, u.State)
	}
	o := asObject(cfg)
	headers, ok := o.Object("headers")
	if !ok || o.Field("toJSON") != "config" || !jsonx.Equal(o.Field("tags"), jsonx.NewArray("x")) {
		t.Fatalf("config = %v", cfg)
	}
	o.Set("level", num(2))
	headers.Set("a", "new")
	for _, arg := range []*jsonx.Object{o, o.ShallowCopy()} {
		if keep, err := reg.StateSurvivesConfigChange(nil, arg); err != nil || !keep {
			t.Fatalf("keep = %v, %v", keep, err)
		}
	}
	check := callback(func(context.Context, []any) (any, error) {
		return repo.EqualStoredConfig(cfg, json.RawMessage(`{"headers":{"a":"new"},"level":2,"tags":["x","y"],"toJSON":"config"}`))
	})
	if got, err := r.run(t.Context(), "inspect", check, `check=>check()`); err != nil || got != true {
		t.Fatalf("stored = %v, %v", got, err)
	}
}

func TestPluginJSONDataRequest(t *testing.T) {
	body := buildPluginBody(t, `{kind:"json",value:{model:"m",tags:[1,2],toJSON:"body",skip:undefined}}`)
	o := asObject(body.Value)
	if o.Field("model") != "m" || !o.Has("skip") || !jsonx.Equal(o.Field("tags"), jsonx.NewArray(num(1), num(2))) {
		t.Fatalf("body = %v", body.Value)
	}
	o.Set("model", "new")
	plan, _, err := core.SerializeRequestBody(body, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	rd, err := plan.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer rd.Close()
	data, err := io.ReadAll(rd)
	const want = `{"model":"new","tags":[1,2],"toJSON":"body"}`
	if err != nil || string(data) != want || plan.ContentLength() != int64(len(want)) {
		t.Fatalf("body = %s, %v", data, err)
	}
}

func TestPluginJSONDeferredErrors(t *testing.T) {
	r := testRealm(t)
	raw, err := r.run(t.Context(), "inspect", nil, `()=>({kind:"test",runtime:{},normalizeImportConfig(u){
		return u.config?{get k(){throw new RangeError("read fail",{cause:{n:1n}})}}:{id:1n}
	}})`)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := Registration(asObject(raw))
	if err != nil {
		t.Fatal(err)
	}
	for getter, want := range map[bool]string{true: "read fail", false: "Do not know how to serialize a BigInt"} {
		cfg, err := reg.NormalizeImportConfig(&shared.UpstreamRecord{Config: getter})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := repo.EqualStoredConfig(cfg, nil); err == nil || err.Error() != want {
			t.Errorf("store = %v, want %s", err, want)
		}
	}
	body := buildPluginBody(t, `{kind:"json",value:{toJSON(){throw new RangeError("original",{cause:1n})}}}`)
	_, _, err = core.SerializeRequestBody(body, nil, nil)
	var ex *Exception
	if !errors.As(err, &ex) || ex.Name != "RangeError" || ex.Message != "original" || ex.Cause == nil {
		t.Fatalf("request error = %T %v", err, err)
	}
}

func TestPluginJSONRuntimeHookChanges(t *testing.T) {
	raw, err := testRealm(t).run(t.Context(), "inspect", nil, `()=>{
		let cfg;
		return {
			kind:"test",normalizeConfig(){
				cfg={level:0};
				Promise.resolve().then(()=>cfg.level++);
				return cfg
			},
			runtime:{
				requiresNetworkForModels(u){if(u.config!==cfg)throw Error("identity");cfg.level++;return false},
				projectManualModels(u){u.config.level++;return []}
			}
		}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := Registration(asObject(raw))
	if err != nil {
		t.Fatal(err)
	}
	u := &shared.UpstreamRecord{}
	u.Config, err = reg.NormalizeConfig(u)
	if err != nil {
		t.Fatal(err)
	}
	if !equalStored(t, u.Config, json.RawMessage(`{"level":1}`)) {
		t.Errorf("initial config = %v", u.Config)
	}
	reg.Runtime.RequiresNetworkForModels(u)
	if _, err = reg.Runtime.ProjectManualModels(u, nil); err != nil {
		t.Fatal(err)
	}
	if !equalStored(t, u.Config, json.RawMessage(`{"level":3}`)) {
		t.Fatalf("config = %v", u.Config)
	}
}

func TestPluginJSONRequestReentry(t *testing.T) {
	r := testRealm(t)
	build, err := r.run(t.Context(), "inspect", nil, `()=>()=>({body:{kind:"json",value:[{id:1}]}})`)
	if err != nil {
		t.Fatal(err)
	}
	req, err := r.run(t.Context(), "buildRequest", build, object())
	if err != nil {
		t.Fatal(err)
	}
	body := requestBody(obj(asObject(req), "body"))
	cb := callback(func(context.Context, []any) (any, error) {
		plan, _, err := core.SerializeRequestBody(body, nil, nil)
		if err != nil {
			return nil, err
		}
		return plan.ContentLength(), nil
	})
	if n, err := r.run(t.Context(), "inspect", cb, `cb=>cb()`); err != nil || n != num(len(`[{"id":1}]`)) {
		t.Fatalf("length = %v, %v", n, err)
	}
}

func TestPluginJSONDescriptorOrder(t *testing.T) {
	body := buildPluginBody(t, `(()=>{
		let ready=false,reads=0;
		const value={get first(){if(!ready)throw Error("early");this.last=++reads;return "read"},last:0};
		Object.defineProperty(value,"toJSON",{value(){ready=true;return this}});
		return {kind:"json",get value(){if(reads)throw Error("read twice");return value}}
	})()`)
	data, err := jsonx.Encode(body.Value)
	if err != nil || string(data) != `{"first":"read","last":1}` {
		t.Fatalf("request = %s, %v", data, err)
	}
}

func TestPluginJSONHookAddsSpecialValues(t *testing.T) {
	raw, err := testRealm(t).run(t.Context(), "inspect", nil, `()=>({
		kind:"test",runtime:{},normalizeImportState(){return [1]},
		normalizeImportConfig({state}){
			state.push(new Date(0), {toJSON(key){return key}});
			return {ok:true}
		},
		stateSurvivesConfigChange(_,cfg){cfg.values=new Set([9,10]);return true}
	})`)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := Registration(asObject(raw))
	if err != nil {
		t.Fatal(err)
	}
	u := &shared.UpstreamRecord{}
	u.State, err = reg.NormalizeImportState(nil)
	if err != nil {
		t.Fatal(err)
	}
	u.Config, err = reg.NormalizeImportConfig(u)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = reg.StateSurvivesConfigChange(nil, u.Config); err != nil {
		t.Fatal(err)
	}
	if !equalStored(t, u.State, json.RawMessage(`[1,{},"2"]`)) || !equalStored(t, u.Config, json.RawMessage(`{"ok":true,"values":[10,9]}`)) {
		t.Fatal("lost hook changes")
	}
}

func jsonHookRegistration(t *testing.T, r *realm, source string) *cp.Registration {
	t.Helper()
	raw, err := r.run(t.Context(), "inspect", nil, source)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := Registration(asObject(raw))
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func TestPluginJSONRawNumberEdits(t *testing.T) {
	r := testRealm(t)
	reg := jsonHookRegistration(t, r, `() => {
		const n=JSON.rawJSON("1.00"), cfg={level:1,n};
		return {kind:"test",runtime:{},normalizeConfig(){return cfg},
			stateSurvivesConfigChange(_,next){
				return next===cfg && next.level===2 && next.n===n
			}
		}
	}`)
	cfg, err := reg.NormalizeConfig(&shared.UpstreamRecord{})
	if err != nil {
		t.Fatal(err)
	}
	o := asObject(cfg)
	o.Set("level", num(2))
	if keep, err := reg.StateSurvivesConfigChange(nil, cfg); err != nil || !keep {
		t.Fatalf("hook = %v, %v", keep, err)
	}
	check := callback(func(context.Context, []any) (any, error) {
		return repo.EqualStoredConfig(cfg, json.RawMessage(`{"level":2,"n":{"rawJSON":"1.00"}}`))
	})
	if got, err := r.run(t.Context(), "inspect", check, `check=>check()`); err != nil || got != true {
		t.Fatalf("stored = %v, %v", got, err)
	}

	n, err := jsonx.RawNumber("3")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		value jsonx.Number
		want  string
	}{{n, `{"level":2,"n":{"rawJSON":"3"}}`}, {num(3), `{"level":2,"n":3}`}} {
		o.Set("n", tc.value)
		if _, err := reg.StateSurvivesConfigChange(nil, cfg); err != nil || !equalStored(t, cfg, json.RawMessage(tc.want)) {
			t.Fatalf("expected %s, got %v, %v", tc.want, cfg, err)
		}
	}
}

func TestPluginJSONRawRequestEdit(t *testing.T) {
	body := buildPluginBody(t, `{kind:"json",value:{model:"m",n:JSON.rawJSON("1.00")}}`)
	asObject(body.Value).Set("model", "new")
	got, err := jsonx.Encode(body.Value)
	if err != nil || string(got) != `{"model":"new","n":1.00}` {
		t.Fatalf("request = %s, %v", got, err)
	}
}

func TestPluginJSONImportArrayOrder(t *testing.T) {
	reg := jsonHookRegistration(t, testRealm(t), `()=>({
		kind:"test",runtime:{},normalizeImportState(){return []},
		normalizeImportConfig({state,config}){
			if(config)state.push({toJSON(){throw Error("too early")}},
				{get n(){throw new RangeError("read fail")}});
			else state.push({toJSON(key){state[1]=3;state.push(4);return key==="0"?1:0}},2);
			return {}
		}
	})`)
	importState := func(fail bool) any {
		t.Helper()
		state, err := reg.NormalizeImportState(nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = reg.NormalizeImportConfig(&shared.UpstreamRecord{State: state, Config: fail}); err != nil {
			t.Fatal(err)
		}
		return state
	}
	state := importState(false)
	for _, want := range []string{`[1,2]`, `[1,3,4]`, `[1,3,4,4]`} {
		if !equalStored(t, state, json.RawMessage(want)) {
			t.Fatalf("expected state %s", want)
		}
	}
	_, err := repo.EqualStoredConfig(importState(true), nil)
	var ex *Exception
	if !errors.As(err, &ex) || ex.Name != "RangeError" || ex.Message != "read fail" {
		t.Fatalf("canonicalization error = %T %v", err, err)
	}
}

func TestPluginJSONConfigGetterUpdatesState(t *testing.T) {
	reg := jsonHookRegistration(t, testRealm(t), `()=>({
		kind:"test",runtime:{},validateCreateState(){return {n:1}},
		normalizeConfig({state}){return {get count(){return ++state.n}}}
	})`)
	state, err := reg.ValidateCreateState(nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := reg.NormalizeConfig(&shared.UpstreamRecord{State: state})
	if err != nil {
		t.Fatal(err)
	}
	if !equalStored(t, cfg, json.RawMessage(`{"count":2}`)) || !equalStored(t, state, json.RawMessage(`{"n":2}`)) {
		t.Fatalf("state after getter = %v", state)
	}
	asObject(state).Set("n", num(5))
	if !equalStored(t, cfg, json.RawMessage(`{"count":6}`)) || !equalStored(t, state, json.RawMessage(`{"n":6}`)) {
		t.Fatalf("state after Go edit and getter = %v", state)
	}
}
