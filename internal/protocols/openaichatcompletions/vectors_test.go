package openaichatcompletions_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaitest"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/protocoltest"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	t.Parallel()
	testvec.RunWith(t, testvec.Options{Markers: protocoltest.Markers, Parallel: true}, testvec.Handlers{
		"openaiChatCompletionsErrorPayloadMessage": openaitest.ErrorPayloadMessage,
		"isOpenAIChatCompletionsErrorEvent": func(c *testvec.Case) {
			c.Check(openaichatcompletions.IsErrorEvent(c.Arg(0)), nil)
		},
		"isOpenAIChatCompletionsTerminalFinishReason": func(c *testvec.Case) {
			c.Check(openaichatcompletions.IsTerminalFinishReason(c.Arg(0)), nil)
		},
		"toOpenAIChatCompletionsInputAssistantMessage": func(c *testvec.Case) {
			message := openaitest.Object(c.Arg(0))
			// Wire fixtures omit undefined properties. Separate tests check ownership.
			result := openaichatcompletions.ToInputMessage(message)
			c.Check(jsonx.Parse(common.JSONText(result)))
			if !jsonx.Equal(message, c.Arg(0)) {
				c.Error("the argument was modified")
			}
		},
		"decodeOpenAIChatCompletionsStream": func(c *testvec.Case) {
			s, options := protocoltest.New(c, 1)
			expected, ok := jsonx.ReadSafeInteger(options.Field("expectedChoices"))
			if !ok {
				expected = 1
			}
			frames, pulled := openaitest.Counted(protocoltest.ResultSource(s, 0, protocoltest.Frame))
			events := openaichatcompletions.DecodeStream(s.Context, frames, int(expected))
			c.Check(protocoltest.CollectResults(s, events, protocoltest.Value, protocoltest.StreamErrorValue), nil)
			openaitest.CheckPulled(s, pulled)
		},
		"reassembleOpenAIChatCompletionsEvents": func(c *testvec.Case) {
			s, _ := protocoltest.New(c, 1)
			chunks, pulled := openaitest.Counted(protocoltest.Source(s, 0, protocoltest.Event))
			result, err := openaichatcompletions.Reassemble(chunks)
			c.Check(result, protocoltest.Describe(err))
			openaitest.CheckPulled(s, pulled)
		},
		"collectOpenAIChatCompletionsProtocolEventsToResult": func(c *testvec.Case) {
			s, _ := protocoltest.New(c, 1)
			frames, pulled := openaitest.Counted(protocoltest.Source(s, 0, protocoltest.ProtocolFrame))
			result, err := openaichatcompletions.CollectResult(frames)
			c.Check(result, protocoltest.Describe(err))
			openaitest.CheckPulled(s, pulled)
		},
		"createOpenAIChatCompletionsEventAccumulator": func(c *testvec.Case) {
			accumulator := openaichatcompletions.NewEventAccumulator()
			results := []any{}
			for _, chunk := range testvec.Arg[*jsonx.Array](c, 0).All() {
				if err := accumulator.Accept(openaitest.Object(chunk)); err != nil {
					c.Fatal(err)
				}
				result, err := accumulator.Result()
				if err != nil {
					c.Fatal(err)
				}
				results = append(results, result)
			}
			c.Check(results, nil)
		},
		"openaiChatCompletionsProtocolFrameToSSEFrame": func(c *testvec.Case) {
			includeUsage, _ := openaitest.Object(c.Arg(1)).Bool("includeUsageChunk")
			frame, ok := openaichatcompletions.FrameToSSE(protocoltest.ProtocolFrame(c.Arg(0)), includeUsage)
			openaitest.CheckFrame(c, frame, ok)
		},
	})
}

func TestMalformedChunks(t *testing.T) {
	t.Parallel()
	const envelope = `{"id":"","object":"chat.completion","created":0,"model":"","choices":[`
	const message = `{"index":0,"logprobs":null,"message":{"role":"assistant","content":null,"refusal":null`
	const notIterable = "Spread syntax requires ...iterable[Symbol.iterator] to be a function"
	for _, test := range []struct{ name, chunk, want, wantError string }{
		{"choices null", `{"choices":null}`, "", "chunk.choices is not iterable"},
		{"choices object", `{"choices":{}}`, "", "chunk.choices is not iterable"},
		{"choices empty text", `{"choices":""}`, envelope + `]}`, ""},
		{"choices text", `{"choices":"ab"}`, "", "Chat Completions choice index must be a non-negative safe integer: undefined"},
		{"choice null", `{"choices":[null]}`, "", "Cannot read properties of null (reading 'index')"},
		{"delta null", `{"choices":[{"index":0,"delta":null}]}`, "", "Cannot convert undefined or null to object"},
		{"delta text", `{"choices":[{"index":0,"delta":"ab"}]}`, envelope + message + `,"0":"a","1":"b"},"finish_reason":"stop"}]}`, ""},
		{"tool_calls object", `{"choices":[{"index":0,"delta":{"tool_calls":{}}}]}`, "", "value is not iterable"},
		{"tool call null", `{"choices":[{"index":0,"delta":{"tool_calls":[null]}}]}`, "", "Cannot read properties of null (reading 'index')"},
		{"logprobs content object", `{"choices":[{"index":0,"delta":{},"logprobs":{"content":{}}}]}`, "", notIterable},
		{"logprobs content number", `{"choices":[{"index":0,"delta":{},"logprobs":{"content":5}}]}`, "", notIterable},
		{"logprobs refusal bool", `{"choices":[{"index":0,"delta":{},"logprobs":{"refusal":true}}]}`, "", notIterable},
		{
			"logprobs content text", `{"choices":[{"index":0,"delta":{},"logprobs":{"content":"ab"}},{"index":0,"delta":{},"logprobs":{"content":"😀c"}}]}`,
			envelope + `{"index":0,"logprobs":{"content":["a","b","😀","c"],"refusal":null},"message":{"role":"assistant","content":null,"refusal":null},"finish_reason":"stop"}]}`, "",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			chunk, err := jsonx.Parse(test.chunk)
			if err != nil {
				t.Fatal(err)
			}
			accumulator := openaichatcompletions.NewEventAccumulator()
			err = accumulator.Accept(chunk.(*jsonx.Object))
			if test.wantError != "" {
				if err == nil || err.Error() != test.wantError {
					t.Errorf("got error %v, want %s", err, test.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			result, err := accumulator.Result()
			if err != nil {
				t.Fatal(err)
			}
			want, err := jsonx.Parse(test.want)
			if err != nil {
				t.Fatal(err)
			}
			if common.JSONText(result) != common.JSONText(want) {
				t.Errorf("got  %s\nwant %s", common.JSONText(result), common.JSONText(want))
			}
		})
	}
}

// A result shares mutable accumulated fields with the accumulator, as the
// reference reassembler does.
func TestResultSharesAccumulatedState(t *testing.T) {
	t.Parallel()
	chunk, err := jsonx.Parse(`{"x":[{"index":0,"t":"a"}],"choices":[{"index":0,"delta":{
		"content":"a","refusal":"a","reasoning_text":"a","reasoning_items":[1],"function_call":{"arguments":"a"},
		"reasoning_details":[{"type":"reasoning.text","text":"a"}],"audio":{"id":"a","data":"a","transcript":"a","expires_at":1},
		"tool_calls":[{"index":0,"function":{"arguments":"a"},"provider_specific_fields":{"a":1},"extra_content":{"google":{"thought_signature":"a"}}}]
	},"logprobs":{"content":[1],"refusal":[1]}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	accumulator := openaichatcompletions.NewEventAccumulator()
	accept := func() string {
		t.Helper()
		if err := accumulator.Accept(chunk.(*jsonx.Object)); err != nil {
			t.Fatal(err)
		}
		return common.JSONText(chunk)
	}
	input := accept()
	first, err := accumulator.Result()
	if err != nil {
		t.Fatal(err)
	}
	before := common.JSONText(first)
	if accept() != input {
		t.Error("the chunk was modified")
	}
	if common.JSONText(first) == before {
		t.Error("the earlier result did not observe later chunks")
	}
	choiceOf := func(result *jsonx.Object) (*jsonx.Object, *jsonx.Object) {
		choices, _ := result.Array("choices")
		choice, _ := choices.At(0).(*jsonx.Object)
		message, _ := choice.Object("message")
		return choice, message
	}
	firstChoice, firstMessage := choiceOf(first)
	check := func(label string, value jsonx.Value, want string) {
		t.Helper()
		if got := common.JSONText(value); got != want {
			t.Errorf("%s: got %s, want %s", label, got, want)
		}
	}
	check("first reasoning_items", firstMessage.Field("reasoning_items"), `[1,1]`)
	check("first reasoning_details", firstMessage.Field("reasoning_details"), `[{"type":"reasoning.text","text":"aa"}]`)
	check("first function_call", firstMessage.Field("function_call"), `{"name":"","arguments":"aa"}`)
	check("first audio data", firstMessage.Field("audio").(*jsonx.Object).Field("data"), `"aa"`)
	check("first audio transcript", firstMessage.Field("audio").(*jsonx.Object).Field("transcript"), `"aa"`)
	check("first logprobs content", firstChoice.Field("logprobs").(*jsonx.Object).Field("content"), `[1,1]`)
	check("first logprobs refusal", firstChoice.Field("logprobs").(*jsonx.Object).Field("refusal"), `[1,1]`)
	check("first message content", firstMessage.Field("content"), `"a"`)
	check("first message refusal", firstMessage.Field("refusal"), `"a"`)

	second, err := accumulator.Result()
	if err != nil {
		t.Fatal(err)
	}
	secondChoice, secondMessage := choiceOf(second)
	check("second message content", secondMessage.Field("content"), `"aa"`)
	check("second message refusal", secondMessage.Field("refusal"), `"aa"`)
	check("second reasoning_items", secondMessage.Field("reasoning_items"), `[1,1]`)
	check("second reasoning_details", secondMessage.Field("reasoning_details"), `[{"type":"reasoning.text","text":"aa"}]`)
	check("second function_call", secondMessage.Field("function_call"), `{"name":"","arguments":"aa"}`)
	check("second audio", secondMessage.Field("audio"), `{"id":"a","expires_at":1,"data":"aa","transcript":"aa"}`)
	check("second logprobs", secondChoice.Field("logprobs"), `{"content":[1,1],"refusal":[1,1]}`)
}

func TestToolCallExtrasPrototype(t *testing.T) {
	t.Parallel()
	assemble := func(t *testing.T, fragment string) string {
		t.Helper()
		chunk, err := jsonx.Parse(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"f","arguments":"{}"}` + fragment + `}]}}]}`)
		if err != nil {
			t.Fatal(err)
		}
		result, err := openaichatcompletions.Reassemble(func(yield func(*jsonx.Object, error) bool) {
			yield(chunk.(*jsonx.Object), nil)
		})
		if err != nil {
			t.Fatal(err)
		}
		choices, _ := result.Array("choices")
		choice, _ := choices.At(0).(*jsonx.Object)
		message, _ := choice.Object("message")
		calls, _ := message.Array("tool_calls")
		return common.JSONText(calls.At(0))
	}
	const base = `"id":"a","type":"function","function":{"name":"f","arguments":"{}"}`
	for fragment, want := range map[string]string{
		`,"__proto__":"x"`:     base,
		`,"__proto__":5`:       base,
		`,"__proto__":null`:    base,
		`,"__proto__":{"x":1}`: base,
		`,"__proto__":{"extra_content":{"google":{"thought_signature":"sig"}}}`:                `"extra_content":{"google":{"thought_signature":"sig"}},` + base,
		`,"__proto__":{"provider_specific_fields":{"a":1}},"provider_specific_fields":{"b":2}`: `"provider_specific_fields":{"b":2},` + base,
	} {
		t.Run(fragment, func(t *testing.T) {
			t.Parallel()
			if got := assemble(t, fragment); got != `{`+want+`}` {
				t.Errorf("got %s, want %s", got, `{`+want+`}`)
			}
		})
	}
}

func TestUndefinedAudio(t *testing.T) {
	message := jsonx.NewObject()
	message.Define("audio", jsonx.Undefined)
	if got := openaichatcompletions.ToInputMessage(message); !got.Has("audio") || got.Field("audio") != jsonx.Undefined {
		t.Fatal(common.JSONText(got))
	}
}

func TestUndefinedAudioID(t *testing.T) {
	m := openaichatcompletions.ToInputMessage(jsonx.NewObject(jsonx.M("audio", jsonx.NewObject())))
	audio, _ := m.Object("audio")
	if !audio.Has("id") || audio.Field("id") != jsonx.Undefined {
		t.Fatal(audio)
	}
}
func TestPartialCallsAfterError(t *testing.T) {
	for _, raw := range []string{`{"tool_calls":[{"index":0,"function":{"arguments":{"toString":0}}}]}`, `{"function_call":{"arguments":{"toString":0}}}`} {
		d, err := jsonx.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		a := openaichatcompletions.NewEventAccumulator()
		chunk := jsonx.NewObject(jsonx.M("choices", jsonx.NewArray(jsonx.NewObject(jsonx.M("index", jsonx.Int(0)), jsonx.M("delta", d)))))
		if err := a.Accept(chunk); err == nil {
			t.Fatal(raw)
		}
		r, err := a.Result()
		if err != nil {
			t.Fatal(err)
		}
		choices, _ := r.Array("choices")
		m, _ := choices.At(0).(*jsonx.Object).Object("message")
		if m.Has("tool_calls") || m.Has("function_call") != d.(*jsonx.Object).Has("function_call") {
			t.Fatal(common.JSONText(m))
		}
	}
	err := openaichatcompletions.NewEventAccumulator().Accept(jsonx.NewObject(jsonx.M("error", "bad")))
	if _, ok := err.(*common.EventError); ok || err == nil {
		t.Fatal(err)
	}
}
func TestUndefinedReasoningKeys(t *testing.T) {
	a := openaichatcompletions.NewEventAccumulator()
	first := jsonx.NewObject(jsonx.M("type", "reasoning.text"), jsonx.M("id", "a"), jsonx.M("format", "f"), jsonx.M("index", jsonx.Int(1)), jsonx.M("text", "x"))
	next := jsonx.NewObject(jsonx.M("type", "reasoning.text"), jsonx.M("text", "y"))
	for _, k := range []string{"id", "format", "index"} {
		next.Define(k, jsonx.Undefined)
	}
	last := jsonx.NewObject(jsonx.M("type", "reasoning.text"))
	last.Define("text", jsonx.Undefined)
	d := jsonx.NewObject(jsonx.M("reasoning_details", jsonx.NewArray(first, next, last)))
	if err := a.Accept(jsonx.NewObject(jsonx.M("choices", jsonx.NewArray(jsonx.NewObject(jsonx.M("index", jsonx.Int(0)), jsonx.M("delta", d)))))); err != nil {
		t.Fatal(err)
	}
	r, err := a.Result()
	if err != nil {
		t.Fatal(err)
	}
	choices, _ := r.Array("choices")
	m, _ := choices.At(0).(*jsonx.Object).Object("message")
	details, _ := m.Array("reasoning_details")
	if details.Len() != 1 || details.At(0).(*jsonx.Object).Field("id") != "a" || details.At(0).(*jsonx.Object).Field("text") != "xy" {
		t.Fatal(common.JSONText(m))
	}
}
