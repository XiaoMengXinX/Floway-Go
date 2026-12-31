//go:build integration

package app_test

import (
	"context"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func runBuiltinRequest(t *testing.T, kind string) {
	t.Helper()
	file, name := "openaiChatCompletions", ""
	switch kind {
	case "azure":
		name = "forces stream"
	case "chatgpt":
		file, name = "responses", "caller prompt cache key, instructions and extra metadata kept"
	case "claude-code":
		file, name = "anthropicMessages", "recognized request is forwarded unchanged"
	case "copilot":
		name = "markers, forced stream, headers"
	case "custom":
		file, name = "pipelines", "chat completions"
	case "kimi-code":
		name = "both lanes, service_tier priority"
	case "ollama":
		name = "max_completion_tokens is renamed"
	case "vertex":
		name = "bare id gets the google publisher"
	}
	reg, err := core.Registry.Get(kind)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("..", "..", "upstreams", kind, "testdata", "vectors", "scenario-"+file+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := j.Parse(string(data))
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows.(*j.Array).All() {
		o := row.(*j.Object)
		if o.Field("name") == name {
			data, err := j.Encode(j.NewArray(o))
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(t.TempDir(), "scenario.json")
			if err := os.WriteFile(file, data, 0600); err != nil {
				t.Fatal(err)
			}
			op := core.ProtocolOp(o.Field("pipeline").(string))
			request := core.UpstreamRequest.With(core.InboundHTTPHeaders.Required())
			switch op {
			case core.OpenAIResponses:
				request = request.With(core.Action.Required())
			case core.AnthropicMessages:
				request = request.With(core.AnthropicBeta.Required())
			}
			// A gateway pipeline projects the ingress record onto the keys the plugin declares.
			entry := p.MustCompose(p.PipelineDef{Name: "archive", Spaces: []*p.Space{core.UpstreamSpace, op.Space()}, Request: request, Response: core.OperationResponseSpec, Stages: []p.Stage{reg.Pipelines[op]}})
			testvec.RunFile(t, file, testvec.Options{Markers: coretest.Markers}, coretest.Scenario(coretest.Options{Pipelines: map[core.ProtocolOp]*p.Pipeline{op: entry}}))
			return
		}
	}
	t.Fatalf("missing scenario %s", name)
}

func TestDevinArchive(t *testing.T) {
	path := os.Getenv("FLOWAY_TEST_DEVIN_ARCHIVE")
	if path == "" {
		t.Skip("set FLOWAY_TEST_DEVIN_ARCHIVE to the Devin 0.2.0 archive")
	}
	initPluginTestPlatform()
	platform.InitFetch(newPluginExchanges(j.NewObject()).Fetch, platform.FetchOptions{})
	c := archiveClient{newPluginFixture(t, j.NewArray()), filepath.Dir(path)}
	c.legacy(t, strings.TrimSuffix(filepath.Base(path), ".flwplg"), "xiaomengxin.devin", "devin")
}

func TestEpochDevinArchive(t *testing.T) {
	path := os.Getenv("FLOWAY_TEST_EPOCH2_DEVIN_ARCHIVE")
	if path == "" {
		t.Skip("set FLOWAY_TEST_EPOCH2_DEVIN_ARCHIVE to the SDK epoch 2 Devin archive")
	}
	const kind = "xiaomengxin.devin:devin"
	initPluginTestPlatform()
	platform.InitFetch(newPluginExchanges(j.NewObject()).Fetch, platform.FetchOptions{})
	model, err := j.Parse(`{"id":"gpt-test","upstreamModelId":"gpt-test","upstreamData":{"family":{"uid":"gpt-test","label":"Test","aliases":[],"models":[{"id":"gpt-test","name":"Test","context":10000,"output":1000}]}}}`)
	if err != nil {
		t.Fatal(err)
	}
	seed := j.NewObject(j.M("kind", kind), j.M("id", "up_devin"), j.M("config", j.NewObject(j.M("apiKey", "cog_fixture"))),
		j.M("models", j.NewArray(j.NewArray("gpt-test", j.NewObject(j.M("openaiChatCompletions", j.NewObject())), model))))
	c := archiveClient{newPluginFixture(t, j.NewArray(seed)), filepath.Dir(path)}
	c.install(t, strings.TrimSuffix(filepath.Base(path), ".flwplg"), kind, "xiaomengxin.devin", 201, "up_devin")
	reg, err := core.Registry.Get(kind)
	if err != nil {
		t.Fatal(err)
	}
	graph, err := p.Compile(reg.Pipelines[core.OpenAIChatCompletions])
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []p.AssertionMode{p.AssertAlways, p.AssertNever} {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		host := p.NewHost(ctx, p.HostOptions{Assertions: mode})
		payload := j.NewObject(j.M("stream", true), j.M("messages", j.NewArray(j.NewObject(j.M("role", "user"), j.M("content", "ping")))))
		req := p.NewRecord(core.Upstream.Of(&shared.UpstreamSnapshot{ID: "up_devin", Kind: kind, Version: 1, Config: j.NewObject(j.M("apiKey", "cog_fixture"))}), core.RequestModel.Of(model.(*j.Object)), core.Payload.Of(payload), core.InboundHTTPHeaders.Of(p.Headers{}))
		calls := 0
		call := host.Run(graph, req, &core.UpstreamServices{Fetcher: func(*shared.UpstreamSnapshot) httpx.Fetcher {
			return func(ctx context.Context, url string, init httpx.FetchInit) (*httpx.Response, error) {
				calls++
				return mockDevinResponse(), nil
			}
		}})
		out, err := call.Wait()
		if err != nil {
			t.Fatal(err)
		}
		res := core.Response.Get(out)
		if !res.OK() {
			t.Fatalf("calls=%d failure=%+v %#v", calls, res.Err, core.OperationErrorOf(res))
		}
		stream, ok := p.AsStream[*j.Object](res.Value.Body)
		if !ok {
			t.Fatal("expected chat stream")
		}
		reader, err := stream.Open(host)
		if err != nil {
			t.Fatal(err)
		}
		var content, finish string
		var tokens float64
		for item, err := range reader.All() {
			if err != nil || !item.OK() {
				t.Fatal(err, item.Err)
			}
			choices, ok := item.Value.Array("choices")
			if !ok || choices.Len() != 1 {
				t.Fatalf("invalid chat event: %v", item.Value)
			}
			choice := choices.At(0).(*j.Object)
			delta, _ := choice.Object("delta")
			text, _ := delta.String("content")
			content += text
			if v, ok := choice.String("finish_reason"); ok {
				finish = v
			}
			if usage, ok := item.Value.Object("usage"); ok {
				tokens, _ = j.ReadFinite(usage.Field("total_tokens"))
			}
		}
		if content != "hello" || finish != "stop" || tokens != 3 || calls != 1 {
			t.Fatalf("%d calls, content %q, finish %q, usage %v", calls, content, finish, tokens)
		}
		if err := host.Cancel(call); err != nil {
			t.Fatal(err)
		}
		if err := host.Close(); err != nil {
			t.Fatal(err)
		}
		host.DrainBackground()
	}

	var requests int
	platform.InitFetch(func(ctx context.Context, url string, init httpx.FetchInit) (*httpx.Response, error) {
		requests++
		return mockDevinResponse(), nil
	}, platform.FetchOptions{})
	r := httptest.NewRequestWithContext(t.Context(), "POST", "http://gw.test/v1/chat/completions", strings.NewReader(`{"model":"gpt-test","stream":true,"messages":[{"role":"user","content":"ping"}]}`))
	r.Header.Set("Authorization", "Bearer raw-k_admin")
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c.ServeHTTP(rec, r)
	c.tasks.Wait()
	body := rec.Body.String()
	if rec.Code != 200 || requests != 1 || !strings.Contains(body, `"content":"hello"`) || !strings.Contains(body, `"finish_reason":"stop"`) || !strings.Contains(body, "data: [DONE]") || strings.Contains(body, `"error":`) {
		t.Fatalf("gateway %d, %d calls: %.600s", rec.Code, requests, body)
	}

	var created struct{ ID string }
	c.request(t, "POST", "/api/upstreams", []byte(`{"kind":"xiaomengxin.devin:devin","name":"Devin","hue":4,
  "config":{"apiKey":"cog_fixture","cacheKeepalive":true}}`), 201, "", &created)
	stored, err := c.options.Repo.Upstreams.GetByID(t.Context(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored == nil || stored.Kind != kind || stored.State != nil {
		t.Fatalf("expected a stored Devin upstream with null state, got %+v", stored)
	}
	config, ok := stored.Config.(*j.Object)
	if !ok || config.Field("apiKey") != "cog_fixture" || config.Field("cacheKeepalive") != true {
		t.Fatalf("unexpected stored config: %v", stored.Config)
	}
}

func mockDevinResponse() *httpx.Response {
	// Connect frames carrying the text delta, usage and end-of-stream metadata.
	const reply = "\x00\x00\x00\x00\x07\x1a\x05hello" +
		"\x00\x00\x00\x00\x08\x3a\x06\x08\x04\x10\x02\x18\x01" +
		"\x02\x00\x00\x00\x02{}"
	return &httpx.Response{Status: 200, Headers: httpx.NewHeaders([]httpx.HeaderLine{{Name: "content-type", Value: "application/connect+proto"}}), Body: io.NopCloser(strings.NewReader(reply))}
}
