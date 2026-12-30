package geminigeneratecontent

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	messages "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	completions "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaichatcompletions"
	responses "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	tt "github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

func TestToolCallReplay(t *testing.T) {
	const messagesRequest = `{"stream":true,"max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`
	const responsesRequest = `{"stream":true,"input":[{"type":"message","role":"user","content":"hi"}]}`
	for _, client := range []struct {
		source             composition.SourceProtocol
		request            string
		keepsLateSignature bool
	}{
		{anthropicmessages.Source, messagesRequest, true},
		{openairesponses.Source, responsesRequest, true},
		{openaichatcompletions.Source, messagesRequest, false},
	} {
		route := composition.Compose(client.source, Target)
		for _, tc := range []struct {
			name, id, late string
			mismatch       bool
		}{
			{"late signature", "", `{"thoughtSignature":"c2ln"}`, false},
			{"late signed text", `,"id":""`, `{"text":"","thoughtSignature":"c2ln"}`, false},
			{"late signed thought", "", `{"thought":true,"thoughtSignature":"c2ln"}`, false},
			{"null id", `,"id":null`, "", true},
			{"numeric id", `,"id":1`, "", true},
		} {
			t.Run(string(client.source.Name())+"/"+tc.name, func(t *testing.T) {
				opts := composition.Options{SidecarCodec: &tt.HandleCodec{Handle: func(int) string { return "sc" }}}
				request := parseObject(t, client.request)
				first, err := route(t.Context(), request, opts)
				if err != nil {
					t.Fatal(err)
				}
				call := `{"functionCall":{"name":"lookup","args":{}` + tc.id + `}}`
				frames := first.Events(func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
					event := parseObject(t, `{"responseId":"r","modelVersion":"g","candidates":[{"index":0,"content":{"role":"model","parts":[`+call+`]},"finishReason":"STOP"}]}`)
					if yield(common.EventFrame(event), nil) && tc.late != "" {
						yield(common.EventFrame(parseObject(t, `{"responseId":"r","modelVersion":"g","candidates":[{"index":0,"content":{"role":"model","parts":[`+tc.late+`]}}]}`)), nil)
					}
				})
				appendToolResult(t, client.source.Name(), request, frames)
				next, err := route(t.Context(), request, opts)
				if tc.mismatch {
					if err == nil || testvec.ErrorName(err) != "Error" || err.Error() != "Authenticated round-trip call ID does not match restored Gemini GenerateContent wire call ID" {
						t.Fatalf("wire ID mismatch: got %v", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				parts := call
				if client.keepsLateSignature {
					parts += "," + tc.late
				}
				want := parseObject(t, `{"contents":[{"role":"user","parts":[{"text":"hi"}]},{"role":"model","parts":[`+parts+`]},
					{"role":"user","parts":[{"functionResponse":{"name":"lookup","response":{"output":"ok"}}}]}]}`)
				if got := next.Target.Field("contents"); !jsonx.Equal(got, want.Field("contents")) {
					t.Fatalf("contents = %s, want %s", common.JSONText(got), common.JSONText(want.Field("contents")))
				}
			})
		}
	}
}

func appendToolResult(t *testing.T, source roundtrip.Protocol, request *jsonx.Object, frames composition.Frames) {
	t.Helper()
	history, _ := request.Array("messages")
	switch source {
	case roundtrip.AnthropicMessages:
		result, err := messages.CollectResult(frames)
		if err != nil {
			t.Fatal(err)
		}
		id := ir.ValueAt(result, ir.Path{"content", 0, "id"}).(string)
		history.Append(jsonx.NewObject(jsonx.M("role", "assistant"), jsonx.M("content", result.Field("content"))),
			parseObject(t, `{"role":"user","content":[{"type":"tool_result","tool_use_id":"`+id+`","content":"ok"}]}`))
	case roundtrip.OpenAIResponses:
		result, err := responses.CollectResult(frames)
		if err != nil {
			t.Fatal(err)
		}
		input, _ := request.Array("input")
		output := ir.ValueAt(result, ir.Path{"output"}).(*jsonx.Array)
		id := ir.ValueAt(output, ir.Path{0, "call_id"}).(string)
		input.Append(output.Items()...)
		input.Append(parseObject(t, `{"type":"function_call_output","call_id":"`+id+`","output":"ok"}`))
	case roundtrip.OpenAIChatCompletions:
		result, err := completions.CollectResult(frames)
		if err != nil {
			t.Fatal(err)
		}
		message := ir.ValueAt(result, ir.Path{"choices", 0, "message"})
		id := ir.ValueAt(message, ir.Path{"tool_calls", 0, "id"}).(string)
		history.Append(message, parseObject(t, `{"role":"tool","tool_call_id":"`+id+`","content":"ok"}`))
	}
}
