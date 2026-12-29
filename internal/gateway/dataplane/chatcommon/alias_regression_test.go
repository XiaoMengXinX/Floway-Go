package chatcommon

import (
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestAliasRulesRejectNullReasoning(t *testing.T) {
	rules := obj(t, `{"reasoning":null}`)
	calls := []struct {
		name string
		call func() (*j.Object, error)
	}{
		{"chat", func() (*j.Object, error) { return ApplyRulesToOpenAIChatCompletions(j.NewObject(), rules) }},
		{"responses", func() (*j.Object, error) { return ApplyRulesToOpenAIResponses(j.NewObject(), rules) }},
		{"anthropic", func() (*j.Object, error) { return ApplyRulesToAnthropicMessages(j.NewObject(), rules) }},
		{"gemini", func() (*j.Object, error) { return ApplyRulesToGeminiGenerateContent(j.NewObject(), rules) }},
	}
	for _, c := range calls {
		if _, err := c.call(); err == nil || err.Error() != "Cannot read properties of null (reading 'effort')" {
			t.Errorf("%s: got %v", c.name, err)
		}
	}
}

func TestAliasRulesPreserveNullServiceTier(t *testing.T) {
	rules := obj(t, `{"serviceTier":null}`)
	chat, err := ApplyRulesToOpenAIChatCompletions(j.NewObject(), rules)
	if err != nil || !chat.Has("service_tier") || chat.Field("service_tier") != nil {
		t.Fatalf("chat: %v %v", chat, err)
	}
	responses, err := ApplyRulesToOpenAIResponses(j.NewObject(), rules)
	if err != nil || !responses.Has("service_tier") || responses.Field("service_tier") != nil {
		t.Fatalf("responses: %v %v", responses, err)
	}
	anthropic, err := ApplyRulesToAnthropicMessages(j.NewObject(), rules)
	if err != nil || !anthropic.Has("service_tier") || anthropic.Field("service_tier") != nil {
		t.Fatalf("anthropic: %v %v", anthropic, err)
	}
	gemini, err := ApplyRulesToGeminiGenerateContent(j.NewObject(), rules)
	if err != nil || !gemini.Has("serviceTier") || gemini.Field("serviceTier") != nil {
		t.Fatalf("gemini: %v %v", gemini, err)
	}
}
func TestAliasEffortAndSpread(t *testing.T) {
	for _, v := range []any{nil, j.Int(1)} {
		r := j.NewObject(j.M("reasoning", j.NewObject(j.M("effort", v))))
		_, a := ApplyRulesToAnthropicMessages(j.NewObject(), r)
		_, g := ApplyRulesToGeminiGenerateContent(j.NewObject(), r)
		if a == nil || g == nil {
			t.Fatal(a, g)
		}
	}
	g, err := ApplyRulesToGeminiGenerateContent(j.NewObject(), obj(t, `{"reasoning":{"effort":"HİGH"}}`))
	if err != nil || object(object(g, "generationConfig"), "thinkingConfig").Field("thinkingLevel") != "HİGH" {
		t.Fatal(g, err)
	}
	r, err := ApplyRulesToOpenAIResponses(obj(t, `{"text":"ab"}`), obj(t, `{"verbosity":"low"}`))
	if err != nil || object(r, "text").Field("1") != "b" {
		t.Fatal(r, err)
	}
}
func TestMalformedTokenEvents(t *testing.T) {
	for _, tc := range []struct {
		f     func(*j.Object) bool
		input string
	}{
		{IsAnthropicMessagesFirstOutputToken, `{"type":"content_block_start"}`}, {IsAnthropicMessagesFirstOutputToken, `{"type":"content_block_delta"}`},
		{IsGeminiGenerateContentFirstOutputToken, `{"candidates":[null]}`}, {IsGeminiGenerateContentFirstOutputToken, `{"candidates":[{"content":{"parts":[{"functionCall":null}]}}]}`},
		{IsOpenAIResponsesFirstOutputToken, `{"type":"response.completed"}`}, {IsOpenAIResponsesFirstOutputToken, `{"type":"response.shell_call_output_content.delta","delta":null}`},
		{IsOpenAIChatCompletionsFirstOutputToken, `{"choices":[null]}`}, {IsOpenAIChatCompletionsFirstOutputToken, `{"choices":[{"delta":{"tool_calls":[null]}}]}`}, {IsOpenAIChatCompletionsFirstOutputToken, `{"choices":[{"delta":{"reasoning_details":[null]}}]}`},
	} {
		t.Run(tc.input, func(t *testing.T) {
			defer func() {
				if _, ok := recover().(*j.TypeError); !ok {
					t.Error("expected TypeError")
				}
			}()
			tc.f(obj(t, tc.input))
		})
	}
}

func TestConfigSpreadAndTerminalOutput(t *testing.T) {
	rules := j.NewObject(j.M("reasoning", j.NewObject(j.M("effort", "high"))))
	for key, apply := range map[string]func(*j.Object, *j.Object) (*j.Object, error){"generationConfig": ApplyRulesToGeminiGenerateContent, "output_config": ApplyRulesToAnthropicMessages} {
		got, err := apply(j.NewObject(j.M(key, "ab")), rules)
		if err != nil || object(got, key).Field("1") != "b" {
			t.Fatal(got, err)
		}
	}
	event := j.NewObject(j.M("type", "response.completed"), j.M("response", j.NewObject(j.M("output", j.NewArray(nil)))))
	if IsOpenAIResponsesFirstOutputToken(event) {
		t.Fatal(event)
	}
	object(event, "response").Delete("output")
	defer func() {
		if e, ok := recover().(*j.TypeError); !ok || e.Error() != "Cannot read properties of undefined (reading 'some')" {
			t.Fatal(e)
		}
	}()
	IsOpenAIResponsesFirstOutputToken(event)
}
