package anthropicmessages

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/openairesponses"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common/testbody"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
)

func TestCountTokensRoute(t *testing.T) {
	runScenarios(t, map[core.ProtocolOp]*p.Pipeline{count: CountTokensTarget, core.OpenAIResponsesInputTokens: openairesponses.InputTokensTarget, core.GeminiGenerateContentCountTokens: geminigeneratecontent.CountTokensTarget}, "count-tokens")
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
		raw = object(c.Decode(raw))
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
	path := "/v1/messages"
	var route common.GatewayHTTPRoute
	switch core.ProtocolOp(str(raw, "route")) {
	case generate:
		if raw.Has("search") {
			route = newRoute(generate, targets, f.provider)
		} else {
			route = NewRoute(targets)
		}
	case count:
		path += "/count_tokens"
		route = NewCountTokensRoute(targets)
	default:
		t.Fatal("unknown route")
	}
	entry, err := p.Compile(route.Pipeline)
	check(t, err)
	db := &store{aliases: array(raw.Field("aliases")), upstreams: array(raw.Field("upstreams")), usage: j.NewArray(), performance: j.NewArray()}
	services := f.services()
	var closeDB func() error
	services.GatewayRepo, closeDB = db.open()
	defer closeDB()
	services.Fetcher = x.fetcher
	services.SubRequestServices = func() *common.GatewayServices {
		child := f.services()
		child.Auth = services.Auth
		child.GatewayRepo = services.GatewayRepo
		child.Fetcher = x.fetcher
		return child
	}
	if ids, ok := raw.Array("upstreamIds"); ok {
		services.Auth.UpstreamIDs = stringsOf(ids)
	}
	if raw.Field("dump") == true {
		d, err := dump.NewDumpAccumulator(t.Context(), keyID, dump.RequestSnapshot{Method: "POST", Path: path}, nil, time.Now().UnixMilli(), dump.AccumulatorOptions{Store: db, Broker: db, Upstreams: db})
		check(t, err)
		services.Dump = d
		services.Capture = d.HTTPCapture
	}
	request := child(raw, "request")
	url := str(request, "url")
	if url == "" {
		url = "https://gw.example" + path
	}
	body := common.HTTPRequestBody{Kind: common.BodyJSON, Value: request.Field("body")}
	if direct, ok := object(body.Value).Object("$body"); ok {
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
				x.record("frame", frames.Len())
				if item.Err != nil {
					frames.Append(fields("$error", child(object(coretest.Value(item)), "error")))
					break
				}
				frame, err := item.Value.Serialize()
				check(t, err)
				frames.Append(frame)
			}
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
	// Finish work already runnable at the current virtual instant, including
	// background drains started when a translator reached its terminal event.
	synctest.Wait()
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
