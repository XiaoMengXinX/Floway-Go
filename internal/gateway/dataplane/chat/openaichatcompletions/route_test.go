package openaichatcompletions

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/openairesponses"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common/testbody"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
)

func newRouteVector(t *testing.T) func(*testvec.Case) {
	targets := map[core.ProtocolOp]*p.Pipeline{op: Target, core.OpenAIResponses: openairesponses.Target, core.GeminiGenerateContent: geminigeneratecontent.Target, core.AnthropicMessages: anthropicmessages.Target}
	route := NewRoute(targets)
	db, err := sqldb.Open(":memory:")
	check(t, err)
	t.Cleanup(func() { check(t, db.Close()) })
	check(t, migrations.Apply(t.Context(), db, migrations.Files))
	store := repo.New(db, repo.Options{})
	former, err := core.Registry.ReplaceAllBuiltinsForTesting(nil)
	check(t, err)
	t.Cleanup(func() { _, err := core.Registry.ReplaceAllBuiltinsForTesting(former); check(t, err) })
	entries := map[bool]*p.Compiled{}
	for _, unsupported := range []bool{true, false} {
		pipes := map[core.ProtocolOp]*p.Pipeline{}
		if !unsupported {
			for api := range targets {
				pipes[api] = fixtureUpstream(api)
			}
		}
		_, err := core.Registry.ReplaceAllBuiltinsForTesting([]*core.Registration{{Kind: "custom", Pipelines: pipes}})
		check(t, err)
		entries[unsupported], err = p.Compile(route.Pipeline)
		check(t, err)
	}
	codec, err := chat.NewAffinityCodec(serverSecret)
	check(t, err)
	return func(c *testvec.Case) {
		raw := c.Raw.ShallowCopy()
		raw.Delete("expect")
		raw = object(c.Decode(raw))
		if raw.Field("route") != string(op) {
			c.Fatal("unexpected route")
		}
		inputs := replaceInputs(c, codec, raw)
		seedModels(c, store, raw)
		defer func() {
			check(c, store.ModelAliases.DeleteAll(c.Context()))
			check(c, store.Performance.DeleteAll(c.Context()))
			check(c, store.Usage.DeleteAll(c.Context()))
			check(c, store.Upstreams.DeleteAll(c.Context()))
		}()
		var actual *j.Object
		synctest.Test(c.TB.(*testing.T), func(t *testing.T) {
			actual = runRoute(t, raw, store, entries[raw.Field("unsupported") == true], route.RenderHostError)
		})
		if actual != nil {
			collectMetrics(c, store, raw, actual)
			compareGolden(c, actual, inputs)
		}
	}
}

func runRoute(t *testing.T, raw *j.Object, db *repo.Repo, entry *p.Compiled, render common.HostErrorRenderer) *j.Object {
	time.Sleep(time.Until(time.UnixMilli(1800000000000)))
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	x := &exchanges{cases: array(raw, "exchanges"), cancel: cancel, trace: j.NewArray(), requests: j.NewArray()}
	auth := &common.GatewayAuth{User: &repo.User{ID: 1, IsAdmin: true}, APIKey: &repo.APIKey{ID: "key_pipeline_test", ServerSecret: serverSecret}, ClientSettings: &contracts.ClientSettings{}}
	if child(raw, "settings").Field("earlyStreamResponse") == true {
		auth.ClientSettings.EarlyStreamResponse.ByProtocol = map[contracts.StreamingHTTPProtocol]contracts.Sourced[bool]{contracts.StreamingHTTPProtocol(op): {Value: true}}
	}
	files := fixtureFiles{files: child(raw, "files")}
	services := &common.GatewayServices{GatewayRepo: db, Auth: auth, RuntimeLocation: "LOCAL", StartedAt: time.Now(), FileStore: files,
		UpstreamServices: core.UpstreamServices{Fetcher: x.fetcher, FileStore: files}}
	var saved savedDump
	if raw.Field("dump") == true {
		d, err := dump.NewDumpAccumulator(t.Context(), auth.APIKey.ID, dump.RequestSnapshot{Method: "POST", Path: "/v1/chat/completions"}, nil, time.Now().UnixMilli(), dump.AccumulatorOptions{Store: &saved, Broker: &saved, Upstreams: db.Upstreams})
		check(t, err)
		services.Dump = d
		services.Capture = d.HTTPCapture
	}
	request := child(raw, "request")
	url := text(request, "url")
	if url == "" {
		url = "https://gw.example/v1/chat/completions"
	}
	body := common.HTTPRequestBody{Kind: common.BodyJSON, Value: request.Field("body")}
	if direct, ok := object(body.Value).Object("$body"); ok {
		body = testbody.RequestBody(direct)
	}
	req := p.NewRecord(core.InboundHTTPHeaders.Of(coretest.Headers(request.Field("headers"))), common.InboundHTTPURL.Of(url),
		common.InboundHTTPMethod.Of("POST"), common.InboundHTTPBody.Of(body))
	if raw.Field("abort") == "start" {
		cancel(errors.New("client gone"))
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
			res = render(common.HostError{Error: err})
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
				// Let cancellation callbacks run before the consumer observes this frame.
				synctest.Wait()
				x.event("frame", frames.Len())
				if item.Err != nil {
					frames.Append(fields("$error", child(object(coretest.Value(item)), "error")))
					break
				}
				frame, err := item.Value.Serialize()
				check(t, err)
				frames.Append(frame)
			}
			check(t, reader.Discard())
		}
	} else {
		data, _, err := common.SerializeBufferedHTTPResponseBody(response.Body)
		check(t, err)
		if data != nil {
			out.Set("body", string(data))
			snapshot.Bytes = data
		} else {
			out.Set("body", nil)
		}
	}
	check(t, host.Cancel(call))
	check(t, host.Close())
	host.DrainBackground()
	synctest.Wait()
	if x.requests.Len() != x.cases.Len() {
		t.Errorf("used %d of %d exchanges, HTTP %d", x.requests.Len(), x.cases.Len(), response.Head.Status)
	}
	out.Set("requests", x.requests)
	if raw.Field("trace") == true {
		out.Set("trace", x.trace)
	}
	if logs.Len() != 0 {
		out.Set("logs", logs)
	}
	if services.Dump != nil {
		check(t, services.Dump.WriteCaptured(t.Context(), snapshot))
		out.Set("dump", saved.value())
	}
	return out
}
