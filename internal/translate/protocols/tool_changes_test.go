package protocols

import (
	"slices"
	"strings"
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

func TestMessagesChatToolChanges(t *testing.T) {
	opts := composition.Options{SidecarCodec: translatetest.NewSignedCodec(strings.Repeat("a", 64))}
	payload := routeObject(t, `{"max_tokens":64,"stream":true,"tools":[
        {"name":"default","input_schema":{"type":"object"}},
        {"name":"lookup","type":"custom","input_schema":{"type":"object"},"defer_loading":true},
        {"name":"other","input_schema":{"type":"object"},"defer_loading":true}
    ],"messages":[{"role":"user","content":"start"},{"role":"assistant","content":"ready"}]}`)
	messages, _ := payload.Array("messages")
	translate := func(names ...string) *composition.Trip {
		t.Helper()
		before := common.JSONText(payload)
		trip, err := RouteAnthropicMessagesViaOpenAIChatCompletions(t.Context(), payload, opts)
		if err != nil {
			t.Fatal(err)
		}
		if common.JSONText(payload) != before {
			t.Fatal("translation modified the original request")
		}
		tools, _ := trip.Target.Array("tools")
		var got []string
		for _, value := range tools.All() {
			fn, _ := value.(*j.Object).Object("function")
			name, _ := fn.String("name")
			got = append(got, name)
		}
		if !slices.Equal(got, names) {
			t.Fatalf("tools = %v, want %v", got, names)
		}
		return trip
	}
	translate("default", "lookup", "other")
	messages.Append(routeObject(t, `{"role":"system","content":[{"type":"text","text":"Use lookup."},
        {"type":"tool_addition","tool":{"type":"tool_reference","name":"lookup"}}]}`),
		routeObject(t, `{"role":"user","content":"question"}`))
	trip := translate("default", "lookup")
	history, _ := trip.Target.Array("messages")
	if !j.Equal(history.At(2), routeObject(t, `{"role":"system","content":"Use lookup."}`)) {
		t.Fatal(common.JSONText(history))
	}
	event := routeObject(t, `{"id":"answer","model":"chat","created":1,"choices":[{"index":0,"delta":{"role":"assistant",
        "tool_calls":[{"index":0,"type":"function","id":"original-call","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
	result, err := wire.CollectResult(trip.Events(func(yield func(common.ProtocolFrame[*j.Object], error) bool) {
		if yield(common.EventFrame(event), nil) {
			yield(common.ProtocolFrame[*j.Object]{Done: true}, nil)
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	content, _ := result.Array("content")
	var call *j.Object
	for _, raw := range content.All() {
		block := raw.(*j.Object)
		if block.Field("type") == "tool_use" {
			call = block
		}
	}
	id, _ := call.String("id")
	if call.Field("name") != "lookup" || id == "" {
		t.Fatal(common.JSONText(result))
	}
	reply := j.NewObject(j.M("type", "tool_result"), j.M("tool_use_id", id), j.M("content", "found"))
	messages.Append(
		j.NewObject(j.M("role", "assistant"), j.M("content", content)),
		j.NewObject(j.M("role", "user"), j.M("content", j.NewArray(reply))),
	)
	checkHistory := func(trip *composition.Trip) {
		t.Helper()
		got, _ := trip.Target.Array("messages")
		if !j.Equal(got.At(5), routeObject(t, `{"role":"tool","tool_call_id":"original-call","content":"found"}`)) {
			t.Fatal(common.JSONText(got))
		}
	}
	checkHistory(translate("default", "lookup"))
	messages.Append(routeObject(t, `{"role":"assistant","content":"done"}`),
		routeObject(t, `{"role":"system","content":[{"type":"tool_removal","tool":{"type":"tool_reference","name":"lookup"}}]}`),
		routeObject(t, `{"role":"user","content":"continue"}`))
	removed := translate("default")
	checkHistory(removed)
	if got, _ := removed.Target.Array("messages"); got.Len() != 8 {
		t.Fatal(common.JSONText(got))
	}
	messages.Append(routeObject(t, `{"role":"system","content":[
        {"type":"tool_addition","tool":{"type":"tool_reference","name":"lookup"}},
        {"type":"tool_removal","tool":{"type":"tool_reference","name":"default"}}]}`))
	translate("lookup")
}

func TestMessagesToolChangeValidation(t *testing.T) {
	for _, tc := range []struct{ ref, reason string }{
		{`null`, "requires a named tool_reference"},
		{`{"type":"tool_reference","name":1}`, "requires a named tool_reference"},
		{`{"type":"mcp_tool_reference","name":"lookup"}`, "requires a named tool_reference"},
		{`{"type":"tool_reference","name":"unknown"}`, "does not reference a declared client tool"},
		{`{"type":"tool_reference","name":"browser"}`, "does not reference a declared client tool"},
	} {
		p := routeObject(t, `{"tools":[{"name":"lookup"},{"type":"web_search_20250305","name":"browser"}],
            "messages":[{"role":"system","content":[{"type":"tool_removal","tool":{"type":"tool_reference","name":"lookup"}}]},
            {"role":"system","content":[{"type":"text","text":"here"},{"type":"tool_addition","tool":`+tc.ref+`}]}]}`)
		_, err := RouteAnthropicMessagesViaOpenAIChatCompletions(t.Context(), p, composition.Options{})
		if input, ok := err.(*shared.InputError); !ok || !strings.HasPrefix(input.Message, "messages.1.content.1.tool: ") || !strings.Contains(input.Message, tc.reason) {
			t.Errorf("%s: %v", tc.ref, err)
		}
	}
	p := routeObject(t, `{"tools":[{"name":"lookup"}],"messages":[{"role":"system","content":[
        {"type":"tool_addition","tool":{"type":"tool_reference","name":"lookup"}}]}]}`)
	for _, route := range []composition.Translator{RouteAnthropicMessagesViaGeminiGenerateContent, RouteAnthropicMessagesViaOpenAIResponses} {
		_, err := route(t.Context(), p, composition.Options{})
		if input, ok := err.(*shared.InputError); !ok || input.Message != "Only text system content is supported." {
			t.Errorf("other route: %v", err)
		}
	}
}

func TestMessagesChatToolChangeScope(t *testing.T) {
	for _, tc := range []struct{ role, want string }{
		{"user", "messages.0.content.0.type: 'tool_removal' content blocks are not supported in user content."},
		{"system", "Anthropic Messages tool_choice names an undeclared tool: lookup"},
	} {
		payload := routeObject(t, `{"tools":[{"name":"lookup"}],"tool_choice":{"type":"tool","name":"lookup"},
			"messages":[{"role":"`+tc.role+`","content":[{"type":"tool_removal","tool":{"type":"tool_reference","name":"lookup"}}]}]}`)
		_, err := RouteAnthropicMessagesViaOpenAIChatCompletions(t.Context(), payload, composition.Options{})
		if input, ok := err.(*shared.InputError); !ok || input.Message != tc.want {
			t.Errorf("%s: got %v, want %s", tc.role, err, tc.want)
		}
	}
}
