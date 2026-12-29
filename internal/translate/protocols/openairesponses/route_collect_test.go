package openairesponses

import (
	"strconv"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	messages "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	generate "github.com/XiaoMengXinX/Floway-Go/internal/protocols/geminigeneratecontent"
	completions "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaichatcompletions"
	responses "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	anthropic "github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/anthropicmessages"
	gemini "github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/geminigeneratecontent"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	tt "github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

func TestCollectResponsesTerminal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, output            string
		anthropic, gemini, chat string
	}{
		{
			"empty_output",
			"",
			`{"stop_reason":"end_turn","content":[{"type":"redacted_thinking","data":"0"}]}`,
			`{"finishReason":"STOP","content":{"parts":[{"thoughtSignature":"0"}],"role":"model"}}`,
			`{"finish_reason":"stop","message":{"role":"assistant","content":null,"refusal":null,"reasoning_details":[{"type":"reasoning.encrypted","data":"0","format":"unknown","index":1}]}}`,
		},
		{
			"empty_text",
			`{"type":"message","id":"msg","role":"assistant","content":[{"type":"output_text","text":""}]}`,
			`{"stop_reason":"end_turn","content":[{"type":"text","text":"","citations":null},{"type":"redacted_thinking","data":"0"}]}`,
			`{"finishReason":"STOP","content":{"parts":[{"thoughtSignature":"0"}],"role":"model"}}`,
			`{"finish_reason":"stop","message":{"role":"assistant","content":null,"refusal":null,"reasoning_details":[{"type":"reasoning.encrypted","data":"0","format":"unknown","index":1}]}}`,
		},
		{
			"refusal",
			`{"type":"message","id":"msg","role":"assistant","content":[{"type":"refusal","refusal":"declined"}]}`,
			`{"stop_reason":"end_turn","stop_details":null,"content":[{"type":"text","text":"declined","citations":null},{"type":"redacted_thinking","data":"0"}]}`,
			`{"finishReason":"STOP","content":{"parts":[{"text":"declined"},{"thoughtSignature":"0"}],"role":"model"}}`,
			`{"finish_reason":"stop","message":{"role":"assistant","content":null,"refusal":"declined","reasoning_details":[{"type":"reasoning.encrypted","data":"0","format":"unknown","index":1}]}}`,
		},
		{
			"reasoning",
			`{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"visible"}],"encrypted_content":"opaque-secret"}`,
			`{"stop_reason":"end_turn","content":[{"type":"thinking","thinking":"visible","signature":"AA=="},{"type":"redacted_thinking","data":"0"}]}`,
			`{"finishReason":"STOP","content":{"parts":[{"thought":true,"text":"visible"},{"thoughtSignature":"0"}],"role":"model"}}`,
			`{"finish_reason":"stop","message":{"role":"assistant","content":null,"refusal":null,"reasoning_text":"visible","reasoning_details":[{"type":"reasoning.summary","summary":"visible","format":"unknown","index":0},{"type":"reasoning.encrypted","data":"0","format":"unknown","index":1}]}}`,
		},
		{
			"reasoning_and_message",
			`{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"visible"}],"encrypted_content":"opaque-secret"},{"type":"message","id":"msg","role":"assistant","content":[{"type":"output_text","text":"Answer"}]}`,
			`{"stop_reason":"end_turn","content":[{"type":"thinking","thinking":"visible","signature":"AA=="},{"type":"text","text":"Answer","citations":null},{"type":"redacted_thinking","data":"0"}]}`,
			`{"finishReason":"STOP","content":{"parts":[{"thought":true,"text":"visible"},{"text":"Answer"},{"thoughtSignature":"0"}],"role":"model"}}`,
			`{"finish_reason":"stop","message":{"role":"assistant","content":"Answer","refusal":null,"reasoning_text":"visible","reasoning_details":[{"type":"reasoning.summary","summary":"visible","format":"unknown","index":0},{"type":"reasoning.encrypted","data":"0","format":"unknown","index":1}]}}`,
		},
		{
			"text_then_calls",
			`{"type":"message","id":"msg","role":"assistant","content":[{"type":"output_text","text":"hello"}]},
            {"type":"function_call","id":"fc_1","call_id":"call_A","name":"lookup","arguments":"{\"__proto__\":{\"key\":1},\"constructor\":\"value\"}"},
            {"type":"function_call","id":"fc_2","call_id":"call_B","name":"reset","arguments":"{}"}`,
			`{"stop_reason":"tool_use","content":[
            {"type":"text","text":"hello","citations":null},
            {"type":"tool_use","id":"call_A","name":"lookup","input":{"__proto__":{"key":1},"constructor":"value"}},
            {"type":"tool_use","id":"call_B","name":"reset","input":{}},
            {"type":"redacted_thinking","data":"0"}]}`,
			`{"finishReason":"STOP","content":{"parts":[
            {"text":"hello"},
            {"functionCall":{"name":"lookup","id":"call_A","args":{"__proto__":{"key":1},"constructor":"value"}}},
            {"functionCall":{"name":"reset","id":"call_B","args":{}}},
            {"thoughtSignature":"0"}],"role":"model"}}`,
			`{"finish_reason":"tool_calls","message":{"role":"assistant","content":"hello","refusal":null,
            "tool_calls":[
              {"id":"call_A","type":"function","function":{"name":"lookup","arguments":"{\"__proto__\":{\"key\":1},\"constructor\":\"value\"}"}},
              {"id":"call_B","type":"function","function":{"name":"reset","arguments":"{}"}}],
            "reasoning_details":[{"type":"reasoning.encrypted","data":"0","format":"unknown","index":1}]}}`,
		},
		{
			"text_then_nonempty_calls",
			`{"type":"message","id":"msg","role":"assistant","content":[{"type":"output_text","text":"hello"}]},
            {"type":"function_call","id":"fc_1","call_id":"call_A","name":"lookup","arguments":"{\"__proto__\":{\"key\":1},\"constructor\":\"value\"}"},
            {"type":"function_call","id":"fc_2","call_id":"call_B","name":"select","arguments":"{\"index\":2}"}`,
			`{"stop_reason":"tool_use","content":[
            {"type":"text","text":"hello","citations":null},
            {"type":"tool_use","id":"call_A","name":"lookup","input":{"__proto__":{"key":1},"constructor":"value"}},
            {"type":"tool_use","id":"call_B","name":"select","input":{"index":2}},
            {"type":"redacted_thinking","data":"0"}]}`,
			`{"finishReason":"STOP","content":{"parts":[
            {"text":"hello"},
            {"functionCall":{"name":"lookup","id":"call_A","args":{"__proto__":{"key":1},"constructor":"value"}}},
            {"functionCall":{"name":"select","id":"call_B","args":{"index":2}}},
            {"thoughtSignature":"0"}],"role":"model"}}`,
			`{"finish_reason":"tool_calls","message":{"role":"assistant","content":"hello","refusal":null,
            "tool_calls":[
              {"id":"call_A","type":"function","function":{"name":"lookup","arguments":"{\"__proto__\":{\"key\":1},\"constructor\":\"value\"}"}},
              {"id":"call_B","type":"function","function":{"name":"select","arguments":"{\"index\":2}"}}],
            "reasoning_details":[{"type":"reasoning.encrypted","data":"0","format":"unknown","index":1}]}}`,
		},
	} {
		for _, client := range []struct {
			source     composition.SourceProtocol
			request    string
			list, want string
			collect    func(composition.Frames) (*jsonx.Object, error)
		}{
			{anthropic.Source, `{"stream":true,"max_tokens":100,"messages":[{"role":"user","content":"hi"}]}`, "", tc.anthropic, messages.CollectResult},
			{gemini.Source, `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`, "candidates", tc.gemini, generate.CollectResult},
			{chat.Source, `{"stream":true,"model":"m","messages":[{"role":"user","content":"hi"}]}`, "choices", tc.chat, completions.CollectResult},
		} {
			for _, mode := range []string{"terminal", "stream"} {
				t.Run(string(client.source.Name())+"/"+tc.name+"/"+mode, func(t *testing.T) {
					codec := &tt.HandleCodec{Handle: strconv.Itoa}
					opts := composition.Options{SidecarCodec: codec}
					request := parseObject(t, client.request)
					hasReasoning := tc.name == "reasoning" || tc.name == "reasoning_and_message"
					if hasReasoning && client.source.Name() == gemini.Source.Name() {
						request.Set("generationConfig", parseObject(t, `{"thinkingConfig":{"includeThoughts":true}}`))
					}
					trip, err := composition.Compose(client.source, Target)(t.Context(), request, opts)
					if err != nil {
						t.Fatal(err)
					}
					terminal := parseObject(t, `{"type":"response.completed","response":{"id":"resp","model":"m","status":"completed","output":[`+tc.output+`]}}`)
					var prefix []*jsonx.Object
					if mode == "stream" {
						events, err := responses.ResultToEvents(terminal.Field("response"), responses.ExpandOptions{})
						if err != nil {
							t.Fatal(err)
						}
						prefix, terminal = events[:len(events)-1], events[len(events)-1]
					}
					frames := func(yield func(frame, error) bool) {
						for _, event := range prefix {
							if !yield(common.EventFrame(event), nil) {
								t.Fatal("stopped before response.completed")
							}
						}
						if yield(common.EventFrame(terminal), nil) {
							t.Error("upstream pulled for EOF after response.completed")
						}
					}
					// Collectors may stop at the client terminal before the translator returns.
					var translated []frame
					for f, err := range trip.Events(frames) {
						if err != nil {
							t.Fatal(err)
						}
						translated = append(translated, f)
					}
					result, err := client.collect(func(yield func(frame, error) bool) {
						for _, f := range translated {
							if !yield(f, nil) {
								return
							}
						}
					})
					if err != nil {
						t.Fatal(err)
					}
					if client.list != "" {
						items, ok := result.Array(client.list)
						if !ok || items.Len() != 1 {
							t.Fatalf("expected one %s entry in %s", client.list, common.JSONText(result))
						}
						result = items.At(0).(*jsonx.Object)
					}
					for key, want := range parseObject(t, client.want).All() {
						if got, ok := result.Get(key); !ok || !jsonx.Equal(got, want) {
							t.Errorf("%s = %s, want %s", key, common.JSONText(got), common.JSONText(want))
						}
					}
					if hasReasoning {
						var turn jsonx.Value
						switch client.source.Name() {
						case anthropic.Source.Name():
							turn = jsonx.NewArray(result)
						case gemini.Source.Name():
							turn = jsonx.NewArray(result.Field("content"))
						case chat.Source.Name():
							turn = result.Field("message")
						}
						native, ok, err := roundtrip.RestoreTurn(t.Context(), client.source.Name(), Target.Name(), turn, codec, client.source.Recognition(), nil)
						if err != nil || !ok {
							t.Fatalf("restore collected turn: ok=%v err=%v", ok, err)
						}
						want, err := jsonx.Parse("[" + tc.output + "]")
						if err != nil {
							t.Fatal(err)
						}
						if !jsonx.Equal(native, want) {
							t.Errorf("restored reasoning = %s, want %s", common.JSONText(native), common.JSONText(want))
						}
					}
				})
			}
		}
	}
}
