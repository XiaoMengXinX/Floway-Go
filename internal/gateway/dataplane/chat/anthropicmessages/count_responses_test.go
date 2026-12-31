package anthropicmessages

import (
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/openairesponses"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestCountTokensViaResponses(t *testing.T) {
	targets := map[core.ProtocolOp]*p.Pipeline{
		count:                                 CountTokensTarget,
		core.OpenAIResponsesInputTokens:       openairesponses.InputTokensTarget,
		core.GeminiGenerateContentCountTokens: geminigeneratecontent.CountTokensTarget,
	}
	mock := map[core.ProtocolOp]*p.Pipeline{core.OpenAIResponsesInputTokens: fixtureUpstream(core.OpenAIResponsesInputTokens)}
	previous, err := core.Registry.ReplaceAllBuiltinsForTesting([]*core.Registration{{Kind: "custom", Pipelines: mock}})
	check(t, err)
	t.Cleanup(func() { _, err := core.Registry.ReplaceAllBuiltinsForTesting(previous); check(t, err) })
	raw := mustJSONObject(t, `{
        "route":"anthropicMessagesCountTokens",
        "upstreams":[{"id":"up1","models":[{"id":"m","endpoints":{"openaiResponses":{}},"options":{"budgetToEffortThresholds":{"lowMax":4096,"mediumMax":8192,"highMax":32768}}}]}],
        "request":{"headers":[["content-type","application/json"]],"body":{"model":"m","messages":[{"role":"user","content":"hi"}],"thinking":{"type":"enabled","budget_tokens":3000},"max_tokens":4096}},
        "exchanges":[{"response":{"status":200,"headers":[["content-type","application/json"]],"body":["{\"object\":\"response.input_tokens\",\"input_tokens\":5}"]}}]
    }`)
	synctest.Test(t, func(t *testing.T) {
		result := runRoute(t, raw, targets)
		if number(result, "status") != 200 || str(result, "body") != `{"input_tokens":5}` {
			t.Fatalf("unexpected count status/body: %v %s", result.Field("status"), str(result, "body"))
		}
		requests := array(result.Field("requests"))
		if requests.Len() != 1 || array(result.Field("usage")).Len() != 0 {
			t.Fatal("expected one non-billable request")
		}
		sent := object(requests.At(0))
		if str(sent, "url") != "https://up1.example/v1/openaiResponsesInputTokens" {
			t.Fatalf("wrong count URL: %s", str(sent, "url"))
		}
		body, err := j.Parse(string(sent.Field("body").([]byte)))
		check(t, err)
		payload := object(body)
		if str(object(payload.Field("reasoning")), "effort") != "low" {
			t.Fatalf("unexpected effort: %s", sent.Field("body"))
		}
		if !payload.Has("input") || payload.Has("stream") || payload.Has("max_output_tokens") {
			t.Fatalf("incorrect count payload: %v", payload)
		}
	})
}
