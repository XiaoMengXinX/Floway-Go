package host

import (
	"context"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func equalStored(t *testing.T, a, b jsonx.Value) bool {
	t.Helper()
	same, err := repo.EqualStoredConfig(a, b)
	if err != nil {
		t.Fatal(err)
	}
	return same
}

const pluginJSONFields = `
	date:new Date(0),item:{toJSON(key){return {key,toJSON(){throw Error("twice")}}}},
	bytes:Buffer.from("a"),values:[new (class {x=2}),new Map(),new Set([9,10,1]),Symbol(),()=>1],
	url:new URL("https://unit.test/x"),error:Object.assign(Error(),{code:42}),
	raw:{toJSON(){return JSON.rawJSON("1.00")}},fn(){},sym:Symbol.for("omit")
`
const pluginJSONText = `"date":"1970-01-01T00:00:00.000Z","item":{"key":"item"},"bytes":{"type":"Buffer","data":[97]},` +
	`"values":[{"x":2},{},{},null,null],"url":"https://unit.test/x","error":{"code":42},"raw":1.00`

func TestPluginJSONStored(t *testing.T) {
	raw, err := testRealm(t).run(t.Context(), "inspect", nil, `()=>({
		kind:"test",runtime:{},normalizeConfig(){return {`+pluginJSONFields+`,token:JSON.rawJSON("1.0")}}
	})`)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := Registration(asObject(raw))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := reg.NormalizeConfig(&shared.UpstreamRecord{})
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"bytes":{"0":97},"date":{},"error":{"code":42},"item":{"key":"item"},"raw":1.00,` +
		`"token":{"rawJSON":"1.0"},"url":{},"values":[{"x":2},{},[1,10,9],null,null]}`
	if !equalStored(t, cfg, json.RawMessage(want)) {
		t.Fatalf("stored config differs from %s", want)
	}
}

func TestPluginJSONStoredIdentity(t *testing.T) {
	raw, err := testRealm(t).run(t.Context(), "inspect", nil, `()=>{
		let state,config,reads=0;
		return {
			kind:"test",runtime:{},serializeBlueprint(){},
			validateCreateState(){return state=new Set([9,10])},
			mergeConfigPatch(){return config={level:1,get n(){return ++reads}}},
			normalizeConfig(u){
				if(this.kind!=="test"||u.config!==config||u.state!==state||reads)throw Error("early copy");
				state.add(1);
				return config
			},
			stateSurvivesConfigChange(_,next){
				if(next!==config||reads)return false;
				next.level++;
				return true
			},
			normalizeImportState(){return state=[new Date(0)]},
			normalizeImportConfig(u){
				"use strict";
				if(this!==undefined||u.state!==state)throw Error("import receiver or state");
				return {a:u.state}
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
	if err != nil {
		t.Fatal(err)
	}
	u.Config, err = reg.MergeConfigPatch(u, object())
	if err != nil {
		t.Fatal(err)
	}
	u.Config, err = reg.NormalizeConfig(u)
	if err != nil {
		t.Fatal(err)
	}
	if asObject(u.Config).Field("level") != num(1) {
		t.Fatal("missing normalized config field")
	}
	if keep, err := reg.StateSurvivesConfigChange(nil, u.Config); err != nil || !keep {
		t.Fatalf("state survives = %v, %v", keep, err)
	}
	if !equalStored(t, u.Config, json.RawMessage(`{"level":2,"n":1}`)) || !equalStored(t, u.State, json.RawMessage(`[1,10,9]`)) {
		t.Fatal("expected hook mutations at storage")
	}
	u.State, err = reg.NormalizeImportState(nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := reg.NormalizeImportConfig(u)
	if err != nil || !equalStored(t, cfg, json.RawMessage(`{"a":[{}]}`)) {
		t.Fatalf("import config = %v, %v", cfg, err)
	}
}

func TestPluginJSONResponse(t *testing.T) {
	r := testRealm(t)
	fn, err := r.run(t.Context(), "inspect", ServerImport, `h=>async()=>{
		const {encodedJsonResponse:encode}=h("@floway-dev/gateway-runtime");
		const res=await encode(new Headers(),{`+pluginJSONFields+`},{status:201});
		const cause=Error("original");
		try{await encode([], {toJSON(){throw cause}});throw Error("missing rejection")}catch(e){if(e!==cause)throw e}
		const empty=await encode([],()=>1);
		return [res.status,res.headers.get("content-length"),await res.text(),await empty.text()].join("|")
	}`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Call(t.Context(), fn, nil)
	want := "201|" + strconv.Itoa(len(pluginJSONText)+2) + "|{" + pluginJSONText + "}|"
	if err != nil || got != want {
		t.Fatalf("response = %v, %v, want %s", got, err, want)
	}
}

func buildPluginBody(t *testing.T, source string) common.HTTPRequestBody {
	t.Helper()
	ctx := t.Context()
	step, err := testRealm(t).run(ctx, "inspect", ServerImport, `h=>{
		const j=h("@floway-dev/json-shared");
		return h("@floway-dev/upstream").createBuildHttpRequestStage("openaiEmbeddings",{
			build(){return {url:"https://unit.test",method:"POST",headers:[],body:`+source+`}}
		})
	}`)
	if err != nil {
		t.Fatal(err)
	}
	var body common.HTTPRequestBody
	sink := p.MustTerminal(p.TerminalDef{Name: "capture", Request: p.Spec{core.OutboundHTTPBody.Required()}, Response: p.Spec{},
		Execute: func(_ context.Context, req p.Record, _ *p.StageScope) (p.Record, error) {
			body = core.OutboundHTTPBody.Get(req)
			return p.Record{}, nil
		}})
	graph, err := p.Compile(p.MustCompose(p.PipelineDef{
		Name: "body", Spaces: []*p.Space{core.UpstreamSpace}, Request: core.UpstreamRequest,
		Response: p.Spec{}, Stages: []p.Stage{step.(p.Stage), sink},
	}))
	if err != nil {
		t.Fatal(err)
	}
	h := p.NewHost(ctx, p.HostOptions{})
	defer h.Close()
	req := p.NewRecord(core.Upstream.Of(&shared.UpstreamSnapshot{}), core.RequestModel.Of(object()), core.Payload.Of(object()))
	call := h.Run(graph, req, nil)
	defer h.Cancel(call)
	if _, err = call.Wait(); err != nil {
		t.Fatal(err)
	}
	return body
}

type pluginJSONStore struct{ jsonx.BlobStore }

func (pluginJSONStore) GetStream(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("a\n")), nil
}

func TestPluginJSONRequest(t *testing.T) {
	body := buildPluginBody(t, `{kind:"json",value:{`+pluginJSONFields+`,lazy:{toJSON(){return j.createLazyText([
		{kind:"blob",blob:{fileKey:"k",encoding:"utf8",rawByteLength:2,textByteLength:2,jsonEscapedByteLength:3}}
	])}},shared:(()=>{
		const item={n:0,toJSON(key){return [key,++this.n]}};
		return [item,item]
	})()}}`)
	plan, _, err := core.SerializeRequestBody(body, nil, pluginJSONStore{})
	if err != nil {
		t.Fatal(err)
	}
	want := `{` + pluginJSONText + `,"lazy":"a\n","shared":[["0",1],["1",2]]}`
	reader, err := plan.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	got, err := io.ReadAll(reader)
	if err != nil || string(got) != want || plan.ContentLength() != int64(len(want)) {
		t.Fatalf("body = %s, %v, length %d, want %s", got, err, plan.ContentLength(), want)
	}
}

func TestPluginJSONRequestErrors(t *testing.T) {
	for _, tc := range []struct{ expr, message string }{
		{`{n:1n}`, "Do not know how to serialize a BigInt"},
		{`(()=>{const x={};x.a=x;return x})()`, "Converting circular structure to JSON"},
		{`{toJSON(){throw new RangeError("late")}}`, "late"},
	} {
		body := buildPluginBody(t, `{kind:"json",value:`+tc.expr+`}`)
		if _, _, err := core.SerializeRequestBody(body, nil, nil); err == nil || err.Error() != tc.message {
			t.Errorf("%s: got %v, want %s", tc.expr, err, tc.message)
		}
	}
}

func TestPluginBuilderMultipart(t *testing.T) {
	body := buildPluginBody(t, `{
		get kind(){if(this.read)throw Error("kind read twice");this.read=true;return "multipart"},
		parts:[{name:"p",value:"first"},{name:"p",value:"second"}]
	}`)
	if body.Kind != common.BodyMultipart || len(body.Parts) != 2 || body.Parts[1].Value != "second" {
		t.Fatalf("multipart = %+v", body)
	}
}
