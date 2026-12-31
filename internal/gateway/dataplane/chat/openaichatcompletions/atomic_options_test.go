package openaichatcompletions

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"strings"
	"testing"
)

func atomicObject(t *testing.T, v string) *j.Object {
	t.Helper()
	o, e := j.Parse(v)
	if e != nil {
		t.Fatal(e)
	}
	return o.(*j.Object)
}
func TestAtomicRequestShaping(t *testing.T) {
	payload := atomicObject(t, `{"messages":[{"role":"developer","content":"instruction"},{"role":"user","content":"question"},{"role":"system","content":"more"}],"response_format":{"type":"json_schema","json_schema":{"schema":{"type":"object","properties":{"ok":{"type":"boolean"}}}}},"max_completion_tokens":256,"reasoning_effort":"none","prompt_cache_key":"x"}`)
	opts := atomicObject(t, `{"openaiChatCompletionsJsonSchemaFallback":"downgrade-json-object","openaiChatCompletionsDisableThinkingStyle":"deepseek-thinking-disabled","openaiChatCompletionsMaxTokensParam":"max_tokens","openaiChatCompletionsContinuousUsageStats":true,"instructionRole":"system","inlineSystem":"rewrite-all","stripPromptCacheKey":true}`)
	out, err := applyJSONSchemaFallback(ShapeRequestPayload(payload, opts), opts)
	if err != nil {
		t.Fatal(err)
	}
	out, err = ApplyRoleCompatibility(out, opts)
	if err != nil {
		t.Fatal(err)
	}
	out = applyMaxTokensParam(applyDisableThinkingStyle(out, opts), opts)
	if out.Has("max_completion_tokens") || out.Field("max_tokens") != j.Int(256) || out.Has("reasoning_effort") || child(out, "thinking").Field("type") != "disabled" || out.Has("prompt_cache_key") {
		t.Fatal("atomic shaping mismatch")
	}
	if child(out, "stream_options").Field("continuous_usage_stats") != true || child(out, "response_format").Field("type") != "json_object" {
		t.Fatal("stream/schema option missing")
	}
	messages := array(out, "messages")
	if messages.Len() != 4 || !strings.Contains(text(object(messages.At(0)), "content"), `"ok":{"type":"boolean"}`) {
		t.Fatal("schema instruction missing")
	}
	for i, want := range []string{"system", "system", "user", "user"} {
		if object(messages.At(i)).Field("role") != want {
			t.Fatalf("role %d", i)
		}
	}
	if payload.Field("reasoning_effort") != "none" || payload.Has("max_tokens") || array(payload, "messages").Len() != 3 {
		t.Fatal("source request changed")
	}
}
func TestAtomicOptionsIndependence(t *testing.T) {
	payload := atomicObject(t, `{"messages":[],"reasoning_effort":"none","max_completion_tokens":12,"max_tokens":5,"stream_options":{"continuous_usage_stats":false},"guardrails":{"mode":"strict"},"safe_prompt":true,"metadata":{"key":"value"}}`)
	opts := atomicObject(t, `{"openaiChatCompletionsMaxTokensParam":"max_tokens"}`)
	out := applyMaxTokensParam(payload, opts)
	if out.Has("max_completion_tokens") || out.Field("max_tokens") != j.Int(5) || out.Field("reasoning_effort") != "none" {
		t.Fatal("explicit legacy limit or effort changed")
	}
	if got := applyMaxTokensParam(atomicObject(t, `{"max_completion_tokens":12,"max_tokens":null}`), opts).Field("max_tokens"); got != j.Int(12) {
		t.Fatal("null precedence")
	}
	if child(ShapeRequestPayload(payload, j.NewObject()), "stream_options").Field("continuous_usage_stats") != false || child(ShapeRequestPayload(j.NewObject(), j.NewObject()), "stream_options").Has("continuous_usage_stats") {
		t.Fatal("default usage override")
	}
	strict := atomicObject(t, `{"openaiChatCompletionsStrictFieldWhitelist":"mistral"}`)
	out, err := applyStrictFieldWhitelist(payload, strict)
	if err != nil || out.Has("metadata") || out.Field("guardrails") != payload.Field("guardrails") || out.Field("safe_prompt") != true {
		t.Fatal("Mistral safeguards changed", err)
	}
	out, err = applyStrictFieldWhitelist(atomicObject(t, `{"messages":[],"max_completion_tokens":12}`), strict)
	if err != nil || out.Has("max_tokens") {
		t.Fatal("strict whitelist must not independently map token field", err)
	}
}
