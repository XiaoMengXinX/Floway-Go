package host

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiaudio"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/rerank"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestGatewayStageProtocols(t *testing.T) {
	realm := testRealm(t)
	file := &common.UploadedFile{Name: "voice.wav", MediaType: "audio/wav", Bytes: []byte{1, 2, 3}}
	audio := &openaiaudio.TranscriptionRequest{Entries: []common.HTTPMultipartPart{{Name: "file", File: file}}}
	edits := &openaiimages.EditsRequest{Images: []openaiimages.EditsSource{{Kind: openaiimages.EditsUpload, File: file}}, Parameters: object("prompt", "edit")}
	d := &decision.Request{Raw: object(), State: decision.Content{Kind: "text", Value: "ping"}, Questions: []decision.Question{{Name: "q", Type: "noul"}}}
	rank := &rerank.Request{Raw: object(), Query: "q", Documents: []any{"doc"}}
	for _, tc := range []struct {
		op           core.ProtocolOp
		payload      any
		check, reply string
		want         any
	}{
		{core.OpenAIAudioTranscriptions, audio, "payload.entries[0].value.bytes[2]===3", `{kind:"text",text:"hello"}`, common.BufferedHTTPBody{}},
		{core.OpenAIImagesEdits, edits, `payload.images[0].file.bytes[1]===2&&payload.parameters.prompt==="edit"`, `{data:[]}`, object()},
		{core.Decision, d, `payload.questions[0].name==="q"&&payload.state.value==="ping"`, `{answers:[{name:"q",type:"noul",noul:1}],raw:{},usage:{}}`, &decision.Response{}},
		{core.Rerank, rank, `payload.documents[0]==="doc"`, `{results:[{index:0,relevanceScore:1}],raw:{}}`, &rerank.Response{}},
		{core.AlphaSearch, object("query", "hello"), `payload.query==="hello"`, `{kind:"bytes",bytes:new Uint8Array([1,2])}`, common.BufferedHTTPBody{}},
	} {
		t.Run(string(tc.op), func(t *testing.T) {
			graph := pluginGraph(t, realm, fmt.Sprintf(`
    const op=%q;
    spaces[1]=U.protocolOpSpaces[op];
    const buildTyped=U.createBuildHttpRequestStage(op,{build({payload}){
     check(%s,"bad payload "+JSON.stringify(payload));
     return {url:"https://mock.test",method:"POST",headers:[],body:{kind:"none"}}
    }});
    const terminal=defineTerminal({name:"result",request:{"outbound.http.body":required()},response:{response:required()},execute(r){
     check(r["outbound.http.body"].kind==="none","body");
     return {response:ok({head:{status:200,headers:[]},body:%s})}
    }});
    const child=compile(pipeline([buildTyped,terminal]));
    return compile(pipeline([defineTerminal({name:"nested",request:{payload:required(),model:required(),upstream:required(),"inbound.http.headers":required()},response:{response:required()},async execute(r,s){
      const call=s.run(child,{...r,payload:{...r.payload}},s.services);
      try{return await call}finally{s.cancel(call)}
    }})]))
   `, tc.op, tc.check, tc.reply))
			stageModes(t, func(t *testing.T, mode p.AssertionMode) {
				res := core.Response.Get(runNative(t, graph, mode, gatewayRequest(tc.payload), &core.UpstreamServices{}))
				if !res.OK() || reflect.TypeOf(res.Value.Body) != reflect.TypeOf(tc.want) {
					t.Fatalf("%T: %v", res.Value.Body, res.Err)
				}
				switch body := res.Value.Body.(type) {
				case *decision.Response:
					if len(body.Answers) != 1 || body.Answers[0].Name != "q" {
						t.Fatal(body)
					}
				case *rerank.Response:
					if len(body.Results) != 1 || body.Results[0].RelevanceScore.Float64() != 1 {
						t.Fatal(body)
					}
				case common.BufferedHTTPBody:
					if body.Text != "hello" && string(body.Bytes) != "\x01\x02" {
						t.Fatal(body)
					}
				}
			})
		})
	}
}

func TestGatewayStageRewrite(t *testing.T) {
	r := testRealm(t)
	g := pluginGraph(t, r, `
 const edit=defineStep({name:"edit",request:{provides:{upstream:required(),"outbound.http.body":required()}},execute(r,s){
  return s.next({...r,upstream:{...r.upstream,config:{id:"after"}},"outbound.http.body":{kind:"json",value:{edited:true}}})
 }});
 return compile(pipeline([decode,build,edit,U.sendHttpStage]))`)
	stageModes(t, func(t *testing.T, mode p.AssertionMode) {
		svc := &core.UpstreamServices{Fetcher: func(u *shared.UpstreamSnapshot) httpx.Fetcher {
			if obj := asObject(u.Config); obj.Field("id") != "after" || u.Version != 3 {
				t.Error(u)
			}
			return func(ctx context.Context, _ string, init httpx.FetchInit) (*httpx.Response, error) {
				b, err := httpx.ReadReplayableBody(ctx, init.Body)
				if err != nil || string(b) != `{"edited":true}` {
					t.Error(string(b), err)
				}
				return mockResponse(200, `{"data":[]}`), nil
			}
		}}
		result := core.Response.Get(runNative(t, g, mode, gatewayRequest(object()), svc))
		if !result.OK() {
			t.Fatal(result.Err)
		}
	})
}

func TestGatewayStageFetcherOverride(t *testing.T) {
	r := testRealm(t)
	g := pluginGraph(t, r, `
 const step=defineStep({name:"override",services:{provides:service()},execute(r,s){
  return s.next(r,{services:{http:{fetcher:u=>async(url,init)=>{
    check(u.id==="mock"&&init.method==="POST"&&init.signal instanceof AbortSignal,"bad input");
    return new Response('{"data":[]}',{status:200,headers:{"content-type":"application/json"}})
  }}}})
 }});
 return compile(pipeline([decode,build,step,U.sendHttpStage]))`)
	stageModes(t, func(t *testing.T, mode p.AssertionMode) {
		res := core.Response.Get(runNative(t, g, mode, gatewayRequest(object()), &core.UpstreamServices{Capture: func(core.CaptureRequest) core.CaptureRecorder {
			t.Error("inherited old capture")
			return &stageCapture{}
		}}))
		if !res.OK() {
			t.Fatal(res.Err)
		}
	})
}

func TestGatewayStageVocabulary(t *testing.T) {
	// The core keys are declared as generic variables, not in a runtime registry.
	files, err := filepath.Glob("../../../upstreams/core/*.go")
	if err != nil {
		t.Fatal(err)
	}
	realm := testRealm(t)
	fields := p.NewRecord(core.Upstream.Of(&shared.UpstreamSnapshot{ID: "u", Kind: "mock", Config: object()}),
		core.InboundHTTPHeaders.Of(p.Headers{}), core.OutboundHTTPURL.Of("https://mock.test/"), core.OutboundHTTPMethod.Of("GET"),
		core.OutboundHTTPHeaders.Of(p.Headers{}), core.OutboundHTTPBody.Of(common.HTTPRequestBody{Kind: common.BodyNone}),
		core.OutboundWSConnectionKey.Of("k"), core.RequestModel.Of(object()), core.Payload.Of(object()),
		core.AnthropicBeta.Of([]string{"beta"}), core.Action.Of(core.ActionGenerate),
		outboundHTTPResponse.Of(p.Ok(core.RawResponse{Head: core.ResponseHead{Status: 204}})),
		core.DialStartedAt.Of(realm.origin), core.Response.Of(core.OperationOK(core.ResponseHead{Status: 200}, object())))
	if len(files) == 0 {
		t.Fatal("missing core source")
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(node ast.Node) bool {
			if call, ok := node.(*ast.CallExpr); ok {
				if idx, ok := call.Fun.(*ast.IndexExpr); ok {
					if sel, ok := idx.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "NewKey" {
						if lit, ok := call.Args[0].(*ast.BasicLit); ok {
							key, _ := strconv.Unquote(lit.Value)
							if key == core.OutboundHTTPRaw.Name() || key == core.OutboundHTTPFramed.Name() {
								// The SDK exposes a single stream before protocol decoding.
								key = outboundHTTPResponse.Name()
							}
							if _, ok := fields.Get(key); !ok {
								t.Errorf("missing round trip for %s", key)
							}
						}
					}
				}
			}
			return true
		})
	}
	identity, err := realm.run(t.Context(), "evaluate", "v=>v")
	if err != nil {
		t.Fatal(err)
	}
	v, err := Call(t.Context(), &Function{identity.(*Reference)}, nil, recordObject(fields))
	if err != nil {
		t.Fatal(err)
	}
	got := gatewayRecord.record(v, core.OpenAIEmbeddings, realm.origin)
	for k, want := range fields.All() {
		v, ok := got.Get(k)
		if !ok || reflect.TypeOf(v) != reflect.TypeOf(want) {
			t.Errorf("%s: got %T, want %T", k, v, want)
		}
	}
	for _, op := range core.ProtocolOps {
		switch op {
		case core.OpenAIChatCompletions, core.OpenAIResponses, core.OpenAIResponsesInputTokens, core.OpenAIAudioSpeech, core.AnthropicMessages, core.AnthropicMessagesCountTokens, core.GeminiGenerateContent, core.GeminiGenerateContentCountTokens, core.OpenAICompletions, core.OpenAIEmbeddings, core.OpenAIImagesGenerations, core.AlphaSearch:
			o := jsonx.NewObject()
			if typedPayload(op, o) != o {
				t.Errorf("expected object for %s", op)
			}
		case core.OpenAIAudioTranscriptions, core.OpenAIImagesEdits, core.Decision, core.Rerank: // Exercised by TestGatewayStageProtocols.
		default:
			t.Errorf("missing payload coverage for %s", op)
		}
	}
}

func TestGatewayStageRequestEdits(t *testing.T) {
	realm := testRealm(t)
	for _, tc := range []struct{ name, body, edit, expected string }{
		{"raw", `{kind:"json",value:{id:JSON.rawJSON('"x"'),model:"before"}}`, `body.value.model="after"`, `{"id":"x","model":"after"}`},
		{"getter", `{kind:"json",value:{get n(){return ++calls},model:"before"}}`, `body.value.model="after"`, `{"n":1,"model":"after"}`},
		{"ordinary", `{kind:"json",value:{model:"before"}}`, `body.value.model="after"`, `{"model":"after"}`},
		{"multipart", `{kind:"multipart",parts:[{name:"id",value:"before"}]}`, `body.parts[0].value="after"`, `after`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := pluginGraph(t, realm, fmt.Sprintf(`
    const b=U.createBuildHttpRequestStage("openaiEmbeddings",{build(){
     let calls=0;
     return {method:"POST",url:"https://mock.test/",headers:[],body:%s}
    }});
    const edit=defineStep({name:"edit",request:{provides:{"outbound.http.body":required()}},execute(r,s){
     const body=r["outbound.http.body"]; %s;return s.next(r)
    }});
    return compile(pipeline([decode,b,edit,U.sendHttpStage]))`, tc.body, tc.edit))
			stageModes(t, func(t *testing.T, m p.AssertionMode) {
				svc := &core.UpstreamServices{Fetcher: func(*shared.UpstreamSnapshot) httpx.Fetcher {
					return func(ctx context.Context, _ string, init httpx.FetchInit) (*httpx.Response, error) {
						data, err := httpx.ReadReplayableBody(ctx, init.Body)
						if err != nil || !strings.Contains(string(data), tc.expected) {
							t.Errorf("%q, %v", data, err)
						}
						return mockResponse(200, `{"data":[]}`), nil
					}
				}}
				runNative(t, g, m, gatewayRequest(object()), svc)
			})
		})
	}
}

func TestGatewayStageRunRequestBody(t *testing.T) {
	graph := pluginGraph(t, testRealm(t), `
 const child = compile(pipeline([decode,U.sendHttpStage],{
   ...req, "outbound.http.url":required,"outbound.http.method":required,
   "outbound.http.headers":required,"outbound.http.body":required
 }));
 return compile(pipeline([defineTerminal({name:"nested",request:{upstream:required(),model:required(),payload:required()},response:{response:required()},async execute(r,s){
   class Payload {toJSON(){return {id:17}}}
   const call=s.run(child,{...r,"outbound.http.url":"https://mock.test",
    "outbound.http.method":"POST","outbound.http.headers":[],"outbound.http.body":{kind:"json",value:new Payload()}},s.services);
   try{return {response:(await call).response}}finally{s.cancel(call)}
 }})]))`)
	stageModes(t, func(t *testing.T, m p.AssertionMode) {
		svc := &core.UpstreamServices{Fetcher: func(*shared.UpstreamSnapshot) httpx.Fetcher {
			return func(ctx context.Context, _ string, init httpx.FetchInit) (*httpx.Response, error) {
				data, err := httpx.ReadReplayableBody(ctx, init.Body)
				if err != nil || string(data) != `{"id":17}` {
					t.Errorf("request body = %q, %v", data, err)
				}
				return mockResponse(200, `{"data":[]}`), nil
			}
		}}
		result := core.Response.Get(runNative(t, graph, m, gatewayRequest(object()), svc))
		if !result.OK() {
			t.Fatal(result.Err)
		}
	})
}

func TestGatewayStageSpeech(t *testing.T) {
	g := pluginGraph(t, testRealm(t), `
 spaces[1]=U.protocolOpSpaces.openaiAudioSpeech;
 const relay=defineStep({name:"relay",response:{needs:{response:required()},provides:{response:required()}},async execute(r,s){
  const out=await s.next(r),{head,body}=out.response.value;
  const copy=P.transformStream(s,body,(item,writer)=>{
   check(item.kind==="audio"?item.chunk[0]===65:item.kind==="sse"&&item.event.type==="speech.audio.done","speech item");
   writer.emit(item)
  });
  return {...out,response:U.operationOk(head,copy)}
 }});
 return compile(pipeline([relay,U.createDecodeProtocolResponseStage("openaiAudioSpeech"),build,U.sendHttpStage]))`)
	stageModes(t, func(t *testing.T, mode p.AssertionMode) {
		for _, tc := range []struct{ media, body string }{
			{"audio/mpeg", "ABC"},
			{"text/event-stream", "data: {\"type\":\"speech.audio.done\"}\n\n"},
		} {
			svc := &core.UpstreamServices{Fetcher: func(*shared.UpstreamSnapshot) httpx.Fetcher {
				return func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
					res := mockResponse(200, tc.body)
					res.Headers = httpx.NewHeaders([]httpx.HeaderLine{{Name: "content-type", Value: tc.media}})
					return res, nil
				}
			}}
			h, out := runNativeHost(t, g, mode, gatewayRequest(object("input", "hello")), svc)
			result := core.Response.Get(out)
			stream, ok := p.AsStream[openaiaudio.SpeechItem](result.Value.Body)
			if !ok {
				t.Fatal(result)
			}
			reader, err := stream.Open(h)
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for item, err := range reader.All() {
				if err != nil || !item.OK() {
					t.Fatal(err, item.Err)
				}
				n++
				if tc.media == "audio/mpeg" {
					if string(item.Value.Bytes) != tc.body {
						t.Fatal(item)
					}
				} else if !openaiaudio.IsSpeechDone(item.Value.Event) || item.Value.Frame.Data != `{"type":"speech.audio.done"}` {
					t.Fatal(item)
				}
			}
			if n != 1 {
				t.Fatal(n)
			}
		}
	})
}
