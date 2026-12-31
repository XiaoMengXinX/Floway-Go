package host

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiaudio"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestGatewayStageDecodeCallbacks(t *testing.T) {
	realm := testRealm(t)
	for _, tc := range []struct {
		name              string
		op                core.ProtocolOp
		status            int
		media, body, want string
	}{
		{"raw", core.OpenAIChatCompletions, 200, "application/x-ndjson", "vendor", "raw:vendor"},
		{"speech", core.OpenAIAudioSpeech, 200, "audio/mpeg", "abc", "raw:abc"},
		{"frames", core.OpenAIChatCompletions, 200, "text/event-stream", "data: vendor\n\n", "frame:vendor"},
		{"error", core.OpenAIChatCompletions, 403, "text/plain", "denied", "denied"},
		{"compact SSE null", core.OpenAIResponses, 204, "text/event-stream", "", "for OpenAI Responses compaction"},
		{"scalar SSE null", core.OpenAIEmbeddings, 204, "text/event-stream", "", "for non-SSE operation"},
		{"compact", core.OpenAIResponses, 200, "application/json", `{"vendor":"mapped"}`, "mapped"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			graph := pluginGraph(t, realm, `
 const op=native;
 spaces[1]=U.protocolOpSpaces[op];
 let saved;
 const observer=pass("observer",(r,s)=>{saved=r;return s.next(r)});
 function inspect({req,head}){
  if(saved)check(req.model===saved.model,"decoder model identity");
  if(saved)check(op==="openaiResponses"?req!==saved:req===saved,"decoder request identity");
  if(op!=="openaiResponses")check(req.upstream?.id==="mock"&&"inbound.http.headers" in req,"full decoder request");
  check(req.model.id==="model"&&req.payload.prompt==="test"&&head.status===200,"decoder context")
 }
 const options={
  async rawStream(context){
   inspect(context);
   const {scope,body}=context;
   check(P.isStream(body),"raw stream");
   return ok(createStream(scope,async function*(producer){
    const reader=producer.open(body);
    try{for await(const item of reader){
     const value="raw:"+new TextDecoder().decode(item.value);
     yield ok(op==="openaiAudioSpeech"?{kind:"audio",chunk:new TextEncoder().encode(value)}:{value})
    }}finally{reader.discard()}
   },{moveResources:[body]}))
  },
  stream(context){
   inspect(context);
   return async function*(frames,signal){
    check(signal instanceof AbortSignal,"decoder signal");
    for await(const item of frames)yield ok({value:"frame:"+item.value.data})
   }
  },
  compact(body,context){inspect(context);return ok({id:body.value.vendor,output:[]})}
 };
 const responses=op==="openaiResponses";
 if(responses)req.action=required;
 if(op==="openaiEmbeddings")delete options.stream;
 const decoder=responses?U.createDecodeOpenAIResponsesStage(options):U.createDecodeProtocolResponseStage(op,options);
 return compile(pipeline([...(op==="openaiAudioSpeech"?[]:[observer]),decoder,build,U.sendHttpStage]))`, string(tc.op))
			svc := &core.UpstreamServices{Fetcher: func(*shared.UpstreamSnapshot) httpx.Fetcher {
				return func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
					res := mockResponse(tc.status, tc.body)
					if tc.status == 204 {
						res.Body = nil
					}
					res.Headers = httpx.NewHeaders([]httpx.HeaderLine{{Name: "content-type", Value: tc.media}})
					return res, nil
				}
			}}
			req := gatewayRequest(object("prompt", "test"))
			if tc.op == core.OpenAIResponses {
				req = req.With(core.Action.Of(core.ActionCompact))
			}
			h, out := runNativeHost(t, graph, p.AssertAlways, req, svc)
			result := core.Response.Get(out)
			if tc.status == 204 {
				if e := core.OperationErrorOf(result); e == nil || e.Kind != core.FailureTransport || !strings.Contains(e.Error(), tc.want) {
					t.Fatal(result)
				}
				return
			}
			if tc.status == 403 {
				if e := core.OperationErrorOf(result); e == nil || e.Kind != core.FailureRaw || e.Body.Text != tc.want {
					t.Fatal(result)
				}
				return
			}
			stream, ok := p.AsStream[any](result.Value.Body)
			if !ok {
				t.Fatal(result)
			}
			reader, err := stream.Open(h)
			if err != nil {
				t.Fatal(err)
			}
			var got string
			for item, err := range reader.All() {
				if err != nil || !item.OK() {
					t.Fatal(err, item.Err)
				}
				switch v := item.Value.(type) {
				case openaiaudio.SpeechItem:
					got += string(v.Bytes)
				case *jsonx.Object:
					if tc.op == core.OpenAIResponses {
						if v.Field("type") == "response.completed" {
							got = textField(obj(v, "response"), "id")
						}
					} else {
						got += textField(v, "value")
					}
				}
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestGatewayStageDecoderCustody(t *testing.T) {
	g := pluginGraph(t, testRealm(t), `
 const op="openaiChatCompletions";
 spaces[1]=U.protocolOpSpaces[op];
 const decoder=U.createDecodeProtocolResponseStage(op,{
  rawStream({body,scope,head}){
   if(body===null)return U.rawError(head,{kind:"text",text:"empty"});
   return ok(createStream(scope,async function*(){throw Error("unexpected pull")},{moveResources:[body]}))
  },
  stream:()=>async function*(){throw Error("unexpected pull")}
 });
 return compile(pipeline([decoder,build,U.sendHttpStage]))`)
	for _, media := range []string{"application/octet-stream", "text/event-stream", "empty"} {
		t.Run(media, func(t *testing.T) {
			data := strings.NewReader("untouched")
			source := &pluginTestReader{Reader: data}
			if media != "empty" {
				t.Cleanup(func() {
					if source.closes != 1 || data.Len() != len("untouched") {
						t.Errorf("source closes=%d, remaining=%d", source.closes, data.Len())
					}
				})
			}
			svc := &core.UpstreamServices{Fetcher: func(*shared.UpstreamSnapshot) httpx.Fetcher {
				return func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
					res := mockResponse(200, "")
					res.Headers = httpx.NewHeaders([]httpx.HeaderLine{{Name: "content-type", Value: media}})
					if media == "empty" {
						res.Body = nil
					} else {
						res.Body = source
					}
					return res, nil
				}
			}}
			result := core.Response.Get(runNative(t, g, p.AssertAlways, gatewayRequest(object()), svc))
			if media == "empty" {
				if e := core.OperationErrorOf(result); e == nil || e.Body.Text != "empty" {
					t.Fatal(result)
				}
			} else if !result.OK() || !p.IsStream(result.Value.Body) {
				t.Fatal(result)
			}
		})
	}
}

func TestGatewayStageSpeechFailure(t *testing.T) {
	g := pluginGraph(t, testRealm(t), `
 spaces[1]=U.protocolOpSpaces.openaiAudioSpeech;
 return compile(pipeline([U.createDecodeProtocolResponseStage("openaiAudioSpeech"),build,U.sendHttpStage]))`)
	svc := &core.UpstreamServices{Fetcher: func(*shared.UpstreamSnapshot) httpx.Fetcher {
		return func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
			res := mockResponse(206, "")
			res.Headers = httpx.NewHeaders([]httpx.HeaderLine{{Name: "content-type", Value: "audio/mpeg"}})
			res.Body = io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF))
			return res, nil
		}
	}}
	stageModes(t, func(t *testing.T, mode p.AssertionMode) {
		h, out := runNativeHost(t, g, mode, gatewayRequest(object()), svc)
		stream := core.Response.Get(out).Value.Body.(p.Stream[openaiaudio.SpeechItem])
		reader, err := stream.Open(h)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Discard()
		item, ok, err := reader.Next()
		var failure *common.StreamError
		if err != nil || !ok || !errors.As(item.Err, &failure) || failure.Kind != common.StreamTransport {
			t.Fatalf("stream failure: %T, %v", item.Err, err)
		}
		if transport, ok := failure.Cause.(*core.TransportFailure); !ok || transport.Kind != core.FailureTransport || !errors.Is(transport, io.ErrUnexpectedEOF) {
			t.Fatalf("cause: %T %v", failure.Cause, failure.Cause)
		}
	})
}
