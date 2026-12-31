package geminigeneratecontent

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/openairesponses"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common/testbody"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/imagecommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
)

func TestCountTokensRoute(t *testing.T) {
	targets := map[core.ProtocolOp]*p.Pipeline{countOp: CountTokensTarget, core.OpenAIResponsesInputTokens: openairesponses.InputTokensTarget, core.AnthropicMessagesCountTokens: anthropicmessages.CountTokensTarget}
	runScenarios(t, targets, "count-tokens")
}

func TestRoute(t *testing.T) {
	targets := map[core.ProtocolOp]*p.Pipeline{
		op: Target, countOp: CountTokensTarget, core.AnthropicMessages: anthropicmessages.Target, core.OpenAIResponsesInputTokens: openairesponses.InputTokensTarget, core.AnthropicMessagesCountTokens: anthropicmessages.CountTokensTarget,
		core.OpenAIChatCompletions: openaichatcompletions.Target, core.OpenAIResponses: openairesponses.Target,
		core.OpenAIImagesGenerations: imagecommon.OpenAIImagesGenerationsTarget, core.OpenAIImagesEdits: imagecommon.OpenAIImagesEditsTarget,
	}
	runScenarios(t, targets, "targets", "affinity", "cancellation", "candidates", "count-tokens", "early-stream", "hosted-tools", "images", "specifics", "stream-errors", "upstream-errors")
}
func runScenarios(t *testing.T, targets map[core.ProtocolOp]*p.Pipeline, files ...string) {
	pipes := map[core.ProtocolOp]*p.Pipeline{}
	for api := range targets {
		pipes[api] = fixtureUpstream(api)
	}
	codec, err := chat.NewAffinityCodec(serverSecret)
	check(t, err)
	run := func(c *testvec.Case) {
		raw := c.Raw.ShallowCopy()
		raw.Delete("expect")
		raw = as(c.Decode(raw))
		inputs := replaceInputs(c, codec, raw)
		mock := pipes
		if raw.Field("unsupported") == true {
			mock = nil
		}
		previous, err := core.Registry.ReplaceAllBuiltinsForTesting([]*core.Registration{{Kind: "custom", Pipelines: mock}})
		check(c, err)
		defer func() { _, err := core.Registry.ReplaceAllBuiltinsForTesting(previous); check(c, err) }()
		var actual *j.Object
		synctest.Test(c.TB.(*testing.T), func(t *testing.T) { actual = runRoute(t, raw, targets) })
		if actual != nil {
			compareGolden(c, actual, inputs)
		}
	}
	for _, file := range files {
		testvec.RunFile(t, "testdata/vectors/scenario-"+file+".json", vectorOptions, run)
	}
}

func runRoute(t *testing.T, raw *j.Object, targets map[core.ProtocolOp]*p.Pipeline) *j.Object {
	time.Sleep(time.Until(time.UnixMilli(1800000000000)))
	ctx, f := newFixture(t, raw)
	x := &exchanges{fixture: f, cases: array(raw.Field("exchanges")), requests: j.NewArray()}
	path := "/v1beta/models/m:generateContent"
	var route common.GatewayHTTPRoute
	if targets[op] == nil {
		route = NewCountTokensRoute(targets)
	} else if raw.Has("search") {
		route = newRoute(targets, f.provider, false)
	} else {
		route = NewRoute(targets)
	}
	entry, err := p.Compile(route.Pipeline)
	check(t, err)
	db := &store{aliases: array(raw.Field("aliases")), upstreams: array(raw.Field("upstreams")), usage: j.NewArray(), performance: j.NewArray()}
	services := f.services()
	var closeDB func() error
	services.GatewayRepo, closeDB = db.open()
	defer closeDB()
	services.Fetcher = x.fetcher
	if raw.Field("dump") == true {
		d, err := dump.NewDumpAccumulator(t.Context(), keyID, dump.RequestSnapshot{Method: "POST", Path: path}, nil, time.Now().UnixMilli(), dump.AccumulatorOptions{Store: db, Broker: db, Upstreams: db})
		check(t, err)
		services.Dump = d
		services.Capture = d.HTTPCapture
	}
	request := field(raw, "request")
	url := str(request, "url")
	if url == "" {
		url = "https://gw.example" + path
	}
	body := common.HTTPRequestBody{Kind: common.BodyJSON, Value: request.Field("body")}
	if direct, ok := as(body.Value).Object("$body"); ok {
		body = testbody.RequestBody(direct)
	}
	req := p.NewRecord(core.InboundHTTPHeaders.Of(coretest.Headers(request.Field("headers"))), common.InboundHTTPURL.Of(url),
		common.InboundHTTPMethod.Of("POST"), common.InboundHTTPBody.Of(body))
	if raw.Field("abort") == "start" {
		f.cancel(errors.New("client gone"))
	}
	logs := j.NewArray()
	host := p.NewHost(ctx, p.HostOptions{OnLog: func(e p.LogEntry) {
		x.mu.Lock()
		defer x.mu.Unlock()
		logs.Append(fields("level", string(e.Level), "stage", e.Stage, "message", e.Message))
	}, OnBackgroundError: func(err error, source p.BackgroundErrorSource) error {
		t.Errorf("background %s: %v", source, err)
		return err
	}})
	call := host.Run(entry, req, services)
	res, err := call.Wait()
	out := j.NewObject()
	if err != nil {
		if ctx.Err() == nil {
			out.Set("thrown", errorValue(err))
			if services.Dump != nil {
				check(t, services.Dump.Failed(err))
			}
			res = route.RenderHostError(common.HostError{Error: err})
		} else {
			res = p.NewRecord(common.InboundHTTPResponseKey.Of(common.HTTPResponseValue{Head: core.ResponseHead{Status: 499}, Body: protocol.BufferedHTTPBody{Kind: protocol.BodyNone}}))
		}
	}
	response := common.InboundHTTPResponseKey.Get(res)
	out.Set("status", j.Int(int64(response.Head.Status)))
	out.Set("headers", coretest.Value(response.Head.Headers))
	snapshot := dump.ResponseSnapshot{Status: &response.Head.Status, Streamed: response.Stream != nil}
	if response.Stream != nil {
		frames := j.NewArray()
		out.Set("frames", frames)
		limit, limited := j.ReadSafeInteger(raw.Field("consume"))
		if !limited || limit > 0 {
			reader, err := response.Stream.Open(host)
			check(t, err)
			for !limited || int64(frames.Len()) < limit {
				item, ok, err := reader.Next()
				check(t, err)
				if !ok {
					break
				}
				// Abort callbacks run in separate goroutines. Observe the frame once
				// callbacks runnable at this virtual instant have finished.
				synctest.Wait()
				x.record("frame", frames.Len())
				if item.Err != nil {
					frames.Append(fields("$error", field(as(coretest.Value(item)), "error")))
					break
				}
				frame, err := item.Value.Serialize()
				check(t, err)
				frames.Append(frame)
			}
			check(t, reader.Discard())
		}
	} else {
		data, defined, err := common.SerializeBufferedHTTPResponseBody(response.Body)
		check(t, err)
		if defined && response.Body.Kind != protocol.BodyNone {
			out.Set("body", string(data))
			snapshot.Bytes = data
		} else {
			out.Set("body", nil)
		}
	}
	if !raw.Has("consume") {
		synctest.Wait()
	}
	check(t, host.Cancel(call))
	check(t, host.Close())
	host.DrainBackground()
	synctest.Wait()
	if x.requests.Len() != x.cases.Len() {
		t.Errorf("used %d of %d exchanges", x.requests.Len(), x.cases.Len())
	}
	out.Set("requests", x.requests)
	f.finish(out)
	out.Set("usage", db.usage)
	out.Set("performance", db.performance)
	if logs.Len() != 0 {
		out.Set("logs", logs)
	}
	if services.Dump != nil {
		check(t, services.Dump.WriteCaptured(t.Context(), snapshot))
		out.Set("dump", db.value())
	}
	return out
}

func TestCountTokensMergedFunctionSignatures(t *testing.T) {
	targets := map[core.ProtocolOp]*p.Pipeline{countOp: CountTokensTarget, core.OpenAIResponsesInputTokens: openairesponses.InputTokensTarget, core.AnthropicMessagesCountTokens: anthropicmessages.CountTokensTarget}
	mock := map[core.ProtocolOp]*p.Pipeline{countOp: fixtureUpstream(countOp)}
	previous, err := core.Registry.ReplaceAllBuiltinsForTesting([]*core.Registration{{Kind: "custom", Pipelines: mock}})
	check(t, err)
	t.Cleanup(func() { _, err := core.Registry.ReplaceAllBuiltinsForTesting(previous); check(t, err) })
	raw, err := j.Parse(`{
 "upstreams":[{"id":"up1","models":[{"id":"m","endpoints":{"geminiGenerateContent":{}},"options":{"mergeConsecutiveSameRole":true}}]}],
 "request":{"url":"http://localhost/v1beta/models/m:countTokens","headers":[["content-type","application/json"]],"body":{"contents":[
 {"role":"model","parts":[{"functionCall":{"name":"a"}}]},
 {"role":"model","parts":[{"functionCall":{"name":"b"}}]}]}},
 "exchanges":[{"response":{"status":200,"headers":[["content-type","application/json"]],"body":["{\"totalTokens\":5}"]}}]
 }`)
	check(t, err)
	synctest.Test(t, func(t *testing.T) {
		result := runRoute(t, as(raw), targets)
		if number(result, "status") != 200 || arr(result, "requests").Len() != 1 {
			t.Fatalf("count response: %s", str(result, "body"))
		}
		body, err := j.Parse(string(as(arr(result, "requests").At(0)).Field("body").([]byte)))
		check(t, err)
		contents := arr(as(body), "contents")
		if contents.Len() != 1 {
			t.Fatalf("expected merged content: %v", body)
		}
		parts := arr(as(contents.At(0)), "parts")
		if parts.Len() != 2 || str(as(parts.At(0)), "thoughtSignature") != "skip_thought_signature_validator" || as(parts.At(1)).Has("thoughtSignature") {
			t.Fatalf("unexpected signatures: %v", body)
		}
	})
}
