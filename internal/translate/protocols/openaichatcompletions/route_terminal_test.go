package openaichatcompletions

import (
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaichatcompletions"
	responses "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/openairesponses"
	tt "github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

func terminalRoute(t *testing.T, translate composition.Translator, request, events string, terminal common.ProtocolFrame[*jsonx.Object]) (composition.Frames, *tt.HandleCodec) {
	t.Helper()
	codec := &tt.HandleCodec{Handle: func(int) string { return "sidecar" }}
	opts := composition.Options{SidecarCodec: codec}
	trip, err := translate(t.Context(), object(parseValue(t, request)), opts)
	if err != nil {
		t.Fatal(err)
	}
	chunks := array(parseValue(t, events))
	translated := trip.Events(func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
		for _, chunk := range chunks.All() {
			if !yield(common.EventFrame(object(chunk)), nil) {
				t.Error("stopped before terminal frame")
				return
			}
		}
		if yield(terminal, nil) {
			t.Error("pulled upstream after terminal frame")
		}
	})
	// Drain the route even when the collector stops at its end marker.
	var frames []common.ProtocolFrame[*jsonx.Object]
	for frame, err := range translated {
		if err != nil {
			t.Fatal(err)
		}
		frames = append(frames, frame)
	}
	return func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
		for _, frame := range frames {
			if !yield(frame, nil) {
				return
			}
		}
	}, codec
}

func decodeTerminalTurn(t *testing.T, codec *tt.HandleCodec, carrier any) *jsonx.Object {
	t.Helper()
	handle, ok := carrier.(string)
	if !ok {
		t.Fatalf("expected sidecar handle, got %v", carrier)
	}
	payload, found, err := codec.Decode(handle)
	if err != nil || !found {
		t.Fatalf("decode %q: found=%v err=%v", handle, found, err)
	}
	return object(object(payload).Field("targetTurn"))
}

func collectChatFromMessages(t *testing.T, body string) (*jsonx.Object, *tt.HandleCodec) {
	t.Helper()
	return collectChatUsage(t, body, `{"input_tokens":7,"output_tokens":0}`, `{"prompt_tokens":7,"completion_tokens":5,"total_tokens":12,"completion_tokens_details":{"reasoning_tokens":2}}`)
}

func collectChatUsage(t *testing.T, body, initialUsage, wantUsage string) (*jsonx.Object, *tt.HandleCodec) {
	t.Helper()
	frames, codec := terminalRoute(t, composition.Compose(Source, anthropicmessages.Target),
		`{"model":"m","stream":true,"max_tokens":32,"messages":[{"role":"user","content":"hi"}]}`,
		`[{"type":"message_start","message":{"id":"msg_1","model":"m","role":"assistant","content":[],"usage":`+initialUsage+`}},`+body+`]`,
		common.EventFrame(object(parseValue(t, `{"type":"message_stop"}`))))
	result, err := chat.CollectResult(frames)
	if err != nil {
		t.Fatal(err)
	}
	checkValue(t, result.Field("usage"), wantUsage)
	return object(array(result.Field("choices")).At(0)), codec
}

func collectResponsesFromChat(t *testing.T, choices ...string) (*jsonx.Object, *tt.HandleCodec) {
	t.Helper()
	frames, codec := terminalRoute(t, composition.Compose(openairesponses.Source, Target),
		`{"model":"m","stream":true,"input":[{"type":"message","role":"user","content":"hi"}]}`,
		`[{"model":"m","choices":[`+strings.Join(choices, `]},{"model":"m","choices":[`)+`]},
		 {"choices":[],"usage":{"prompt_tokens":7,"completion_tokens":5,"total_tokens":12,"completion_tokens_details":{"reasoning_tokens":2}}}]`,
		common.DoneFrame[*jsonx.Object]())
	result, err := responses.CollectResult(frames)
	if err != nil {
		t.Fatal(err)
	}
	response := object(result)
	checkValue(t, response.Field("usage"), `{"input_tokens":7,"output_tokens":5,"total_tokens":12,"output_tokens_details":{"reasoning_tokens":2}}`)
	return response, codec
}

func TestMessagesToChatTerminal(t *testing.T) {
	const usage = `"usage":{"output_tokens":5,"output_tokens_details":{"thinking_tokens":2}}`

	const end = `{"type":"message_delta","delta":{"stop_reason":"end_turn"},` + usage + `}`
	const answer = `{"type":"content_block_start","index":2,"content_block":{"type":"text","text":"Answer"}},
 {"type":"content_block_stop","index":2},`
	t.Run("plain refusal text", func(t *testing.T) {
		choice, _ := collectChatFromMessages(t, `
 {"type":"content_block_start","index":0,"content_block":{"type":"text","text":"I cannot help with that."}},
 {"type":"content_block_stop","index":0},`+end)
		checkValue(t, choice.Field("finish_reason"), `"stop"`)
		message := object(choice.Field("message"))
		checkValue(t, message.Field("content"), `"I cannot help with that."`)
		checkValue(t, message.Field("refusal"), "null")
	})
	t.Run("empty text delta", func(t *testing.T) {
		choice, _ := collectChatFromMessages(t, `
 {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}},
 {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":""}},
 {"type":"content_block_stop","index":0},`+end)
		checkValue(t, choice.Field("finish_reason"), `"stop"`)
		checkValue(t, object(choice.Field("message")).Field("content"), "null")
	})
	t.Run("thinking and redacted thinking", func(t *testing.T) {
		choice, codec := collectChatFromMessages(t, `
 {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"Visible","signature":""}},
 {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"signed"}},
 {"type":"content_block_stop","index":0},
 {"type":"content_block_start","index":1,"content_block":{"type":"redacted_thinking","data":"opaque"}},
 {"type":"content_block_stop","index":1},`+answer+end)
		checkValue(t, choice.Field("finish_reason"), `"stop"`)
		message := object(choice.Field("message"))
		checkValue(t, message.Field("content"), `"Answer"`)
		checkValue(t, message.Field("reasoning_text"), `"Visible"`)
		details := array(message.Field("reasoning_details"))
		checkValue(t, details.At(0), `{"type":"reasoning.summary","summary":"Visible","format":"unknown","index":0}`)
		carrier := object(details.At(1))
		checkValue(t, carrier.Field("type"), `"reasoning.encrypted"`)
		turn := decodeTerminalTurn(t, codec, carrier.Field("data"))
		blocks := array(turn.Field("content"))
		checkValue(t, object(blocks.At(0)).Field("signature"), `"signed"`)
		checkValue(t, blocks.At(1), `{"type":"redacted_thinking","data":"opaque"}`)
	})
	t.Run("two thinking blocks", func(t *testing.T) {
		choice, _ := collectChatFromMessages(t, `
 {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"First","signature":"a"}},
 {"type":"content_block_stop","index":0},
 {"type":"content_block_start","index":1,"content_block":{"type":"thinking","thinking":"Second","signature":"b"}},
 {"type":"content_block_stop","index":1},`+answer+end)
		checkValue(t, choice.Field("finish_reason"), `"stop"`)
		message := object(choice.Field("message"))
		checkValue(t, message.Field("reasoning_text"), `"FirstSecond"`)
		checkValue(t, message.Field("content"), `"Answer"`)
	})
	t.Run("empty object delta", func(t *testing.T) {
		choice, _ := collectChatFromMessages(t, `
 {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"tool_empty","name":"Ping","input":{}}},
 {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{}"}},
 {"type":"content_block_stop","index":0},
 {"type":"message_delta","delta":{"stop_reason":"tool_use"},`+usage+`}`)
		checkValue(t, choice.Field("finish_reason"), `"tool_calls"`)
		checkValue(t, object(choice.Field("message")).Field("tool_calls"), `[{"id":"tool_empty","type":"function","function":{"name":"Ping","arguments":"{}"}}]`)
	})
	t.Run("max tokens", func(t *testing.T) {
		choice, _ := collectChatFromMessages(t, `
 {"type":"content_block_start","index":0,"content_block":{"type":"text","text":"Partial"}},
 {"type":"content_block_stop","index":0},
 {"type":"message_delta","delta":{"stop_reason":"max_tokens"},`+usage+`}`)
		checkValue(t, choice.Field("finish_reason"), `"length"`)
		checkValue(t, object(choice.Field("message")).Field("content"), `"Partial"`)
	})
	t.Run("reasoning usage at start", func(t *testing.T) {
		choice, _ := collectChatUsage(t, `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`,
			`{"input_tokens":7,"cache_read_input_tokens":3,"cache_creation_input_tokens":4,"output_tokens":0,"output_tokens_details":{"thinking_tokens":2}}`,
			`{"prompt_tokens":14,"completion_tokens":5,"total_tokens":19,"prompt_tokens_details":{"cached_tokens":3,"cache_creation_input_tokens":4},"completion_tokens_details":{"reasoning_tokens":2}}`)
		checkValue(t, choice.Field("finish_reason"), `"stop"`)
	})
	t.Run("cache and reasoning usage", func(t *testing.T) {
		choice, _ := collectChatUsage(t, end, `{"input_tokens":7,"cache_read_input_tokens":3,"cache_creation_input_tokens":4,"output_tokens":0}`,
			`{"prompt_tokens":14,"completion_tokens":5,"total_tokens":19,"prompt_tokens_details":{"cached_tokens":3,"cache_creation_input_tokens":4},"completion_tokens_details":{"reasoning_tokens":2}}`)
		checkValue(t, choice.Field("finish_reason"), `"stop"`)
	})
	t.Run("tools", func(t *testing.T) {
		choice, _ := collectChatFromMessages(t, `
		 {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"tool_A","name":"Read_1","input":{"__proto__":{"x":1},"constructor":false}}},
		 {"type":"content_block_stop","index":0},
		 {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"tool_B","name":"Ping","input":{}}},
		 {"type":"content_block_stop","index":1},
		 {"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"tool_C","name":"Echo","input":{}}},
		 {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"__proto__\":1,"}},
		 {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"\"constructor\":2}"}},
		 {"type":"content_block_stop","index":2},
		 {"type":"message_delta","delta":{"stop_reason":"tool_use"},`+usage+`}`)
		checkValue(t, choice.Field("finish_reason"), `"tool_calls"`)
		checkValue(t, object(choice.Field("message")).Field("tool_calls"), `[
		 {"id":"tool_A","type":"function","function":{"name":"Read_1","arguments":"{\"__proto__\":{\"x\":1},\"constructor\":false}"}},
		 {"id":"tool_B","type":"function","function":{"name":"Ping","arguments":"{}"}},
		 {"id":"tool_C","type":"function","function":{"name":"Echo","arguments":"{\"__proto__\":1,\"constructor\":2}"}}]`)
	})
	t.Run("empty", func(t *testing.T) {
		choice, _ := collectChatFromMessages(t, `{"type":"message_delta","delta":{"stop_reason":"end_turn"},`+usage+`}`)
		checkValue(t, choice.Field("finish_reason"), `"stop"`)
		checkValue(t, object(choice.Field("message")).Field("content"), "null")
	})
	t.Run("refusal", func(t *testing.T) {
		choice, _ := collectChatFromMessages(t, `
		 {"type":"content_block_start","index":0,"content_block":{"type":"text","text":"Sorry."}},
		 {"type":"content_block_stop","index":0},
		 {"type":"message_delta","delta":{"stop_reason":"refusal","stop_details":{"type":"refusal","category":"other","explanation":"declined"}},`+usage+`}`)
		checkValue(t, choice.Field("finish_reason"), `"content_filter"`)
		checkValue(t, object(choice.Field("message")).Field("content"), `"Sorry."`)
		checkValue(t, object(choice.Field("message")).Field("refusal"), `"declined"`)
	})
}

func TestChatToResponsesTerminal(t *testing.T) {

	t.Run("plain refusal text", func(t *testing.T) {
		response, _ := collectResponsesFromChat(t, `{"index":0,"delta":{"content":"I cannot help with that."},"finish_reason":"stop"}`)
		checkValue(t, response.Field("status"), `"completed"`)
		checkValue(t, object(array(response.Field("output")).At(0)).Field("content"), `[{"type":"output_text","text":"I cannot help with that.","annotations":[],"logprobs":[]}]`)
	})
	for _, tc := range []struct {
		name, reasoning string
		messageIndex    int
	}{
		{"visible and opaque reasoning", `"reasoning_text":"Visible",`, 1},
		{"opaque reasoning only", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response, codec := collectResponsesFromChat(t, `{"index":0,"delta":{`+tc.reasoning+`"reasoning_opaque":"opaque","content":"Answer"},"finish_reason":"stop"}`)
			checkValue(t, response.Field("status"), `"completed"`)
			output := array(response.Field("output"))
			if output.Len() != tc.messageIndex+2 {
				t.Fatalf("got %d output items", output.Len())
			}
			if tc.messageIndex == 1 {
				reasoning := object(output.At(0))
				checkValue(t, reasoning.Field("type"), `"reasoning"`)
				checkValue(t, reasoning.Field("summary"), `[{"type":"summary_text","text":"Visible"}]`)
			}
			message := object(output.At(tc.messageIndex))
			checkValue(t, message.Field("type"), `"message"`)
			checkValue(t, message.Field("content"), `[{"type":"output_text","text":"Answer","annotations":[],"logprobs":[]}]`)
			carrier := object(output.At(output.Len() - 1))
			checkValue(t, carrier.Field("type"), `"reasoning"`)
			checkValue(t, carrier.Field("summary"), `[]`)
			if content := array(carrier.Field("content")); content != nil && content.Len() != 0 {
				t.Fatal("unexpected readable reasoning in sidecar")
			}
			turn := decodeTerminalTurn(t, codec, carrier.Field("encrypted_content"))
			checkValue(t, turn.Field("reasoning_opaque"), `"opaque"`)
		})
	}
	t.Run("tools", func(t *testing.T) {
		response, _ := collectResponsesFromChat(t, `{"index":0,"delta":{"tool_calls":[
		 {"index":0,"type":"function","id":"call_A","function":{"name":"Read_1","arguments":"{\"__proto__\":{\"x\":1},\"constructor\":false}"}},
		 {"index":1,"type":"function","id":"call_B","function":{"name":"Ping","arguments":""}}
		 ]},"finish_reason":"tool_calls"}`)
		output := array(response.Field("output"))
		for i, want := range []string{
			`{"type":"function_call","call_id":"call_A","name":"Read_1","arguments":"{\"__proto__\":{\"x\":1},\"constructor\":false}","status":"completed"}`,
			`{"type":"function_call","call_id":"call_B","name":"Ping","arguments":"","status":"completed"}`,
		} {
			call := object(output.At(i)).ShallowCopy()
			call.Delete("id")
			checkValue(t, call, want)
		}
	})
	t.Run("empty", func(t *testing.T) {
		response, _ := collectResponsesFromChat(t, `{"index":0,"delta":{"content":""},"finish_reason":"stop"}`)
		checkValue(t, response.Field("status"), `"completed"`)
		output := array(response.Field("output"))
		if output.Len() != 1 || object(output.At(0)).Field("encrypted_content") != "sidecar" {
			t.Fatal("expected only the sidecar")
		}
	})
	t.Run("refusal before normal stop", func(t *testing.T) {
		response, _ := collectResponsesFromChat(t, `{"index":0,"delta":{"refusal":"declined"},"finish_reason":null}`,
			`{"index":0,"delta":{},"finish_reason":"stop"}`)
		checkValue(t, response.Field("status"), `"completed"`)
		checkValue(t, object(array(response.Field("output")).At(0)).Field("content"), `[{"type":"refusal","refusal":"declined"}]`)
	})
	t.Run("refusal with normal stop", func(t *testing.T) {
		response, _ := collectResponsesFromChat(t, `{"index":0,"delta":{"refusal":"declined"},"finish_reason":"stop"}`)
		checkValue(t, response.Field("status"), `"completed"`)
		checkValue(t, object(array(response.Field("output")).At(0)).Field("content"), `[{"type":"refusal","refusal":"declined"}]`)
	})
	t.Run("refusal", func(t *testing.T) {
		response, _ := collectResponsesFromChat(t, `{"index":0,"delta":{"refusal":"declined"},"finish_reason":"content_filter"}`)
		checkValue(t, response.Field("status"), `"incomplete"`)
		checkValue(t, object(array(response.Field("output")).At(0)).Field("content"), `[{"type":"refusal","refusal":"declined"}]`)
	})
}
