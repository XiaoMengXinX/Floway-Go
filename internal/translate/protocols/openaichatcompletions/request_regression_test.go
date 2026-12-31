package openaichatcompletions

import (
	"encoding/hex"
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/openairesponses"
	tt "github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

func parseValue(t *testing.T, text string) any {
	t.Helper()
	v, err := jsonx.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func checkValue(t *testing.T, got any, want string) {
	t.Helper()
	if diff := testvec.Diff(parseValue(t, want), got); diff != "" {
		t.Fatal(diff)
	}
}

func checkError(t *testing.T, err error, class, message string) {
	t.Helper()
	if err == nil || testvec.ErrorName(err) != class || err.Error() != message {
		t.Fatalf("got %T %v, want %s %q", err, err, class, message)
	}
}

func TestConversationValues(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, turns, want string }{
		{"missing and null text", `[
			{"kind":"client","items":[{"type":"message","role":"user","content":[{"type":"text"},{"type":"text","text":null}]}]},
			{"kind":"assistant","items":[{"type":"message","content":[{"type":"text","text":null},{"type":"text"}]},{"type":"function_call","name":"f"}]},
			{"kind":"client","items":[{"type":"tool_result","call_id":"i","output":[{"type":"text"},{"type":"text","text":"x"}]}]}
		]`, `[{"role":"user","content":""},{"role":"assistant","content":"","tool_calls":[{"type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"tool","tool_call_id":"i","content":"x"}]`},
		{"document image detail", `[{"kind":"client","items":[{"type":"message","role":"user","content":[{"type":"document","document":{"source":{"source_kind":"content","content":[{"type":"image","image":{"source_kind":"url","url":"u"},"detail":"high"}]}}}]}]}]`,
			`[{"role":"user","content":[{"type":"text","text":"<document>"},{"type":"image_url","image_url":{"url":"u","detail":"high"}},{"type":"text","text":"</document>"}]}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ConversationFromIR(tt.Turns(parseValue(t, tc.turns)), nil)
			if err != nil {
				t.Fatal(err)
			}
			checkValue(t, got, tc.want)
		})
	}
}

func TestRequestNullFields(t *testing.T) {
	t.Parallel()
	settings, err := SettingsFromIR(object(parseValue(t, `{"reasoning_effort":null,"prompt_cache_options":null,"metadata":null}`)))
	if err != nil {
		t.Fatal(err)
	}
	checkValue(t, settings, `{"metadata":null,"prompt_cache_options":{}}`)
	_, err = UsageFromIR(object(parseValue(t, `{"input_tokens_inclusive":null}`)))
	checkError(t, err, "RangeError", "input_tokens_inclusive must be a non-negative safe integer: null")
	_, err = HeaderFromIR(tt.Header(parseValue(t, `{"settings":{"stream":true},"tools":[{"type":"function","name":"f","parameters":null}]}`)))
	checkError(t, err, "TypeError", "Cannot read properties of null (reading 'type')")
}

func TestAudioDataURLMIME(t *testing.T) {
	convert := func(mime string) (*jsonx.Array, error) {
		turns := tt.Turns(parseValue(t, `[{"kind":"client","items":[{"type":"message","role":"user","content":[{"type":"audio","audio":{"source_kind":"url","url":"data:`+mime+`;base64,QQ=="}}]}]}]`))
		return ConversationFromIR(turns, nil)
	}
	got, err := convert("AUDIO/WAV")
	if err != nil {
		t.Fatal(err)
	}
	checkValue(t, got, `[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"QQ==","format":"wav"}}]}]`)
	_, err = convert("audİo/wav")
	checkError(t, err, "TranslateInputException", "Cannot translate audio MIME type 'audİo/wav' to OpenAI Chat Completions.")
}

func TestConversationErrorBeforeHeader(t *testing.T) {
	t.Parallel()
	turns := tt.Turns(parseValue(t, `[{"kind":"client","items":[{"type":"message","role":"user","content":[{"type":"audio","audio":{"media_type":"audio/ogg"}}]}]}]`))
	_, err := PayloadFromSegments(ir.Header{Settings: jsonx.NewObject(jsonx.M("stream", false))}, turns, nil)
	checkError(t, err, "TranslateInputException", "Cannot translate audio MIME type 'audio/ogg' to OpenAI Chat Completions.")
}

func TestLegacyFunctionWithoutName(t *testing.T) {
	t.Parallel()
	reading, err := ReadRequest(object(parseValue(t, `{"messages":[
		{"role":"assistant","function_call":{"arguments":"{}"}},
		{"role":"function","content":[{"text":"hey","extra":1}]}
	]}`)))
	if err != nil {
		t.Fatal(err)
	}
	var turns []ir.Turn
	for _, slot := range reading.Turns {
		result, err := slot.ToIR()
		if err != nil {
			t.Fatal(err)
		}
		turns = append(turns, result...)
	}
	checkValue(t, tt.TurnsValue(turns), `[
		{"kind":"assistant","items":[{"type":"function_call","arguments":"{}"}]},
		{"kind":"client","items":[{"type":"tool_result","output":[{"type":"text","text":"hey"}]}]}
	]`)
}

func TestMalformedRequestTools(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, input, message string }{
		{"calls", `{"messages":[{"role":"assistant","tool_calls":{}}],"user":null}`, "(message.tool_calls ?? []).map is not a function"},
		{"tools", `{"messages":[],"tools":{}}`, "declarations?.map is not a function"},
		{"allowed tools", `{"messages":[],"tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"auto"}}}`, "Cannot read properties of undefined (reading 'map')"},
		{"selector", `{"messages":[],"tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"auto","tools":[null]}}}`, "Cannot read properties of null (reading 'type')"},
		{"null tool", `{"messages":[],"tools":[null]}`, "Cannot read properties of null (reading 'type')"},
		{"custom declaration", `{"messages":[],"tools":[{"type":"custom"}]}`, "Cannot read properties of undefined (reading 'format')"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := ReadRequest(object(parseValue(t, tc.input)))
			checkError(t, err, "TypeError", tc.message)
		})
	}
}

func TestRequestFieldOrderAndContent(t *testing.T) {
	t.Parallel()
	_, err := ReadRequest(object(parseValue(t, `{"messages":[],"stop":{},"response_format":null}`)))
	checkError(t, err, "TypeError", "Cannot read properties of null (reading 'type')")
	for _, role := range []string{"assistant", "system"} {
		reading, err := ReadRequest(object(parseValue(t, `{"messages":[{"role":"`+role+`","content":{}}]}`)))
		if err != nil {
			t.Fatal(err)
		}
		_, err = reading.Turns[0].ToIR()
		checkError(t, err, "TypeError", "(message.content ?? []).map is not a function")
	}
	turns := tt.Turns(parseValue(t, `[{"kind":"client","items":[{"type":"message","role":"user","content":[{"type":"image","image":{"source_kind":"file","file_id":"x"}}]},{"type":"tool_result","call_id":"t","output":[{"type":"file","file":{"source_kind":"url","url":"a"}}]}]}]`))
	_, err = ConversationFromIR(turns, nil)
	checkError(t, err, "TranslateInputException", "Cannot translate file_id-only image content to OpenAI Chat Completions.")
}

func TestConversationCoercion(t *testing.T) {
	t.Parallel()
	turns := tt.Turns(parseValue(t, `[
 {"kind":"client","items":[{"type":"message","role":"user","content":[{"type":"text","text":0},{"type":"text","text":false}]}]},
 {"kind":"assistant","items":[{"type":"message","content":[{"type":"text","text":{}},{"type":"text","text":[null]}]}]},
 {"kind":"client","items":[{"type":"message","role":"user","content":[{"type":"file","file":{"source_kind":"base64","media_type":null,"data":"a"}},{"type":"image","image":{"source_kind":"base64","media_type":"image/png","data":1}}]}]}
 ]`))
	messages, err := ConversationFromIR(turns, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkValue(t, messages, `[{"role":"user","content":"0false"},{"role":"assistant","content":"[object Object]"},{"role":"user","content":[{"type":"file","file":{"file_data":"data:application/octet-stream;base64,a"}},{"type":"image_url","image_url":{"url":"data:image/png;base64,1"}}]}]`)
	for _, part := range []string{`{"type":"image"}`, `{"type":"document","document":{}}`, `{"type":"document","document":{"source":{"source_kind":"content","content":[{"type":"image"}]}}}`} {
		turns := tt.Turns(parseValue(t, `[{"kind":"client","items":[{"type":"message","role":"user","content":[`+part+`]}]}]`))
		_, err := ConversationFromIR(turns, nil)
		checkError(t, err, "TypeError", "Cannot read properties of undefined (reading 'source_kind')")
	}
}

func TestReplayChannels(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ content, digest, candidates string }{
		{`[1]`, "4c10577ac66bacae", `[""]`},
		{`[{"type":"text"}]`, "72b3901326910746", `[""]`},
		{`[{"type":"text","text":"foo"},{"type":"video","refusal":"hey"}]`, "489b40255fd00efc", `["foo","hey"]`},
		{`[{"type":"output_text","text":"a"},{"type":"refusal","refusal":"b"}]`, "311a8ab9a0aa7a14", `["","b"]`},
	} {
		turn := object(parseValue(t, `{"role":"assistant","content":`+tc.content+`}`))
		digest, err := ComputeTurnDigest(turn)
		if err != nil || hex.EncodeToString(digest) != tc.digest {
			t.Fatalf("%s: digest %x, %v", tc.content, digest, err)
		}
		candidates, err := Source.Recognition().CollectCandidates(turn)
		if err != nil {
			t.Fatal(err)
		}
		checkValue(t, jsonx.NewArray(candidates...), tc.candidates)
	}
	turn := object(parseValue(t, `{"role":"assistant","content":[null]}`))
	_, err := ComputeTurnDigest(turn)
	checkError(t, err, "TypeError", "Cannot read properties of null (reading 'type')")
	_, err = Source.Recognition().CollectCandidates(turn)
	checkError(t, err, "TypeError", "Cannot read properties of null (reading 'type')")
	turn.Set("content", jsonx.NewObject())
	_, err = ComputeTurnDigest(turn)
	checkError(t, err, "TypeError", "parts is not iterable")
	candidates, err := Source.Recognition().CollectCandidates(turn)
	if err != nil || len(candidates) != 0 {
		t.Fatalf("candidates %v, %v", candidates, err)
	}
}

func TestNullUserFile(t *testing.T) {
	t.Parallel()
	reading, err := ReadRequest(object(parseValue(t, `{"messages":[{"role":"user","content":[{"type":"file","file":null}]}]}`)))
	if err != nil {
		t.Fatal(err)
	}
	_, err = reading.Turns[0].ToIR()
	checkError(t, err, "TypeError", "Cannot read properties of null (reading 'filename')")
}

func TestReplayToolCalls(t *testing.T) {
	t.Parallel()
	const (
		iteration = " is not iterable (cannot read property Symbol(Symbol.iterator))"
		input     = "Cannot read properties of undefined (reading 'input')"
		name      = "Cannot read properties of undefined (reading 'name')"
		nullType  = "Cannot read properties of null (reading 'type')"
		mapping   = "turn.tool_calls.map is not a function"
	)
	for _, tc := range []struct{ calls, candidateError, digestError string }{
		{`null`, "", ""},
		{`[]`, "", ""},
		{`[null]`, nullType, nullType},
		{`[{"type":"function","function":null}]`, "Cannot read properties of null (reading 'arguments')", "Cannot read properties of null (reading 'name')"},
		{`false`, "boolean false" + iteration, ""},
		{`1`, "number 1" + iteration, ""},
		{`{}`, "object" + iteration, ""},
		{`{"toString":1}`, "object" + iteration, ""},
		{`{"length":1}`, "object" + iteration, mapping},
		{`"a"`, input, mapping},
		{`"😀"`, input, mapping},
		{`[false]`, input, name},
		{`[1]`, input, name},
		{`[{}]`, input, name},
		{`[[]]`, input, name},
		{`[[null]]`, input, name},
		{`["a"]`, input, name},
		{`["😀"]`, input, name},
		{`[{"length":1}]`, input, name},
		{`[{"toString":1}]`, input, name},
	} {
		t.Run(tc.calls, func(t *testing.T) {
			turn := object(parseValue(t, `{"tool_calls":`+tc.calls+`}`))
			candidates, err := Source.Recognition().CollectCandidates(turn)
			if tc.candidateError != "" {
				checkError(t, err, "TypeError", tc.candidateError)
			} else if err != nil || len(candidates) != 0 {
				t.Fatalf("candidates %v, %v", candidates, err)
			}
			digest, err := ComputeTurnDigest(turn)
			if tc.digestError != "" {
				checkError(t, err, "TypeError", tc.digestError)
			} else if err != nil || hex.EncodeToString(digest) != "5e58951fb8b784ee" {
				t.Fatalf("digest %x, %v", digest, err)
			}
		})
	}
}

func TestLegacyCallNameCollisions(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"1", "false", "null"} {
		reading, err := ReadRequest(object(parseValue(t, `{"messages":[
			{"role":"assistant","function_call":{"name":`+name+`}},
			{"role":"assistant","function_call":{"name":"`+name+`"}},
			{"role":"function","name":"`+name+`"},
			{"role":"function","name":`+name+`}
		]}`)))
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, slot := range reading.Turns {
			turns, err := slot.ToIR()
			if err != nil {
				t.Fatal(err)
			}
			for _, turn := range turns {
				for _, item := range turn.Items {
					id, _ := item.String("call_id")
					ids = append(ids, id)
				}
			}
		}
		base := "legacy__" + name + "__0"
		if !slices.Equal(ids, []string{base, base + "_1", base + "_1", base}) {
			t.Errorf("name %s: got %v", name, ids)
		}
	}
}

func TestInheritedAudioFormats(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ format, mime, inline string }{
		{"constructor", "function Object() { [native code] }", `{"data":"AA=="}`},
		{"toString", "function toString() { [native code] }", `{"data":"AA=="}`},
		{"__proto__", "[object Object]", `{"mimeType":{},"data":"AA=="}`},
		{"ogg", "audio/ogg", `{"mimeType":"audio/ogg","data":"AA=="}`},
	} {
		payload := object(parseValue(t, `{"stream":true,"messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"format":"`+tc.format+`","data":"AA=="}}]}]}`))
		responses, err := composition.Compose(Source, openairesponses.Target)(t.Context(), payload, composition.Options{})
		if err != nil {
			t.Fatal(err)
		}
		checkValue(t, responses.Target.Field("input"), `[{"type":"message","role":"user","content":[{"type":"input_audio","audio_url":"data:`+tc.mime+`;base64,AA=="}]}]`)
		trip, err := composition.Compose(Source, geminigeneratecontent.Target)(t.Context(), payload, composition.Options{})
		if err != nil {
			t.Fatal(err)
		}
		checkValue(t, trip.Target.Field("contents"), `[{"role":"user","parts":[{"inlineData":`+tc.inline+`}]}]`)
	}
}

func TestDocumentConversionBeforeOpening(t *testing.T) {
	t.Parallel()
	turns := tt.Turns(parseValue(t, `[{"kind":"client","items":[{"type":"message","role":"user","content":[{"type":"document","document":{"title":5,"source":{"source_kind":"media","media":{"source_kind":"url","url":"https://example/x"}}}}]}]}]`))
	_, err := ConversationFromIR(turns, nil)
	checkError(t, err, "TranslateInputException", "Cannot translate a file URL to OpenAI Chat Completions.")
}

func TestCustomToolFormatValues(t *testing.T) {
	t.Parallel()
	_, err := toolFromIR(object(parseValue(t, `{"type":"custom","name":"x","format":null}`)))
	checkError(t, err, "TypeError", "Cannot read properties of null (reading 'type')")
	for _, format := range []string{`5`, `true`, `"x"`, `[]`} {
		tool, err := toolFromIR(object(parseValue(t, `{"type":"custom","name":"x","format":`+format+`}`)))
		if err != nil {
			t.Fatal(err)
		}
		checkValue(t, tool.Field("custom").(*jsonx.Object).Field("format"), `{"type":"text"}`)
	}
	tool, err := toolFromIR(object(parseValue(t, `{"type":"custom","name":"x"}`)))
	if err != nil {
		t.Fatal(err)
	}
	if tool.Field("custom").(*jsonx.Object).Has("format") {
		t.Fatalf("missing format should be omitted")
	}
}

func TestHeaderContinuousUsageNotForced(t *testing.T) {
	t.Parallel()
	header, err := HeaderFromIR(tt.Header(parseValue(t, `{"settings":{"stream":true}}`)))
	if err != nil {
		t.Fatal(err)
	}
	checkValue(t, header.Field("stream_options"), `{"include_usage":true}`)
}
