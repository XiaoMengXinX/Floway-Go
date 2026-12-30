package openairesponses

import (
	"encoding/hex"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/openaichatcompletions"
)

func parseObject(t *testing.T, raw string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return v.(*jsonx.Object)
}

func requireError(t *testing.T, err error, name, message string) {
	t.Helper()
	if err == nil || testvec.ErrorName(err) != name || err.Error() != message {
		t.Fatalf("got %s %v, want %s %q", testvec.ErrorName(err), err, name, message)
	}
}

func TestAssistantTextAccess(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ value, missing string }{
		{`{"type":"text"}`, "undefined"},
		{`{"type":"text","text":null}`, "null"},
	} {
		item := parseObject(t, `{"type":"message","content":[`+tc.value+`]}`)
		_, err := ConversationFromIR([]ir.Turn{{Kind: ir.AssistantTurn, Items: []*jsonx.Object{item}}}, true)
		requireError(t, err, "TypeError", "Cannot read properties of "+tc.missing+" (reading 'chunks')")
	}
}

func TestSegmentConversion(t *testing.T) {
	t.Parallel()
	header := ir.Header{Settings: parseObject(t, `{"stream":false}`)}
	message := parseObject(t, `{"type":"message","role":"user","content":[{"type":"audio","audio":{"source_kind":"base64","media_type":"audio/ogg","data":"AA=="}}]}`)
	turns := []ir.Turn{{Kind: ir.ClientTurn, Items: []*jsonx.Object{message}}}
	_, err := PayloadFromSegments(header, turns)
	requireError(t, err, "Error", "A translation target requires a streaming request, but the IR states a non-streaming one.")

	header.Settings.Set("stream", true)
	turns[0].Items[0] = parseObject(t, `{"type":"message","role":"user","content":[{"type":"document","document":{"source":{"source_kind":"content","content":[{"type":"image","image":{"source_kind":"url","url":"https://example.org/a"},"detail":"high"}]}}}]}`)
	p, err := PayloadFromSegments(header, turns)
	if err != nil {
		t.Fatal(err)
	}
	input, _ := p.Array("input")
	content, _ := input.At(0).(*jsonx.Object).Array("content")
	if got := common.JSONText(content.At(1)); got != `{"type":"input_image","image_url":"https://example.org/a","detail":"high"}` {
		t.Fatal(got)
	}
}

func TestExplicitNullFields(t *testing.T) {
	t.Parallel()
	settings, err := SettingsFromIR(parseObject(t, `{"reasoning_effort":null,"prompt_cache_options":null,"output_format":{"type":"json_schema","schema":null}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := common.JSONText(settings); got != `{"prompt_cache_options":{},"text":{"format":{"type":"json_schema","name":"response","schema":null}}}` {
		t.Fatal(got)
	}
	_, err = HeaderFromIR(ir.Header{Settings: parseObject(t, `{"stream":true}`), Tools: []*jsonx.Object{parseObject(t, `{"type":"function","name":"f","parameters":null}`)}})
	requireError(t, err, "TypeError", "Cannot read properties of null (reading 'type')")
	_, err = UsageFromIR(parseObject(t, `{"input_tokens_inclusive":null}`))
	requireError(t, err, "RangeError", "input_tokens_inclusive must be a non-negative safe integer: null")
}

func TestReadMalformedFields(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, payload, class, message string }{
		{"namespace", `{"input":[],"tools":[{"type":"namespace","name":"ns"}]}`, "TypeError", "Cannot read properties of undefined (reading 'flatMap')"},
		{"additional_tools", `{"input":[{"type":"additional_tools"}]}`, "TypeError", "Cannot read properties of undefined (reading 'type')"},
		{"tools", `{"input":[],"tools":{}}`, "TypeError", "(payload.tools ?? []) is not iterable"},
		{"include", `{"input":[],"include":{}}`, "TypeError", "payload.include.includes is not a function"},
		{"assistant", `{"input":[{"type":"message","role":"assistant","content":{}}]}`, "TypeError", "message.content.map is not a function"},
		{"system", `{"input":[{"type":"message","role":"system","content":{}}]}`, "TypeError", "message.content.map is not a function"},
		{"developer", `{"input":[{"type":"message","role":"developer","content":5}]}`, "TypeError", "message.content.map is not a function"},
		{"tool", `{"input":[{"type":"function_call_output","call_id":"x","output":{}}]}`, "TypeError", "output.map is not a function"},
		{"reasoning", `{"input":[{"type":"reasoning","summary":[],"content":{}}]}`, "TypeError", "(item.content ?? []).flatMap is not a function"},
		{"instructions", `{"input":[],"instructions":1}`, "TypeError", "Cannot read properties of undefined (reading 'some')"},
		{"null summary", `{"input":[{"type":"reasoning","summary":[{"type":"summary_text","text":null}]}]}`, "TypeError", "Cannot read properties of null (reading 'chunks')"},
		{"number summary", `{"input":[{"type":"reasoning","summary":[{"type":"summary_text","text":0}]}]}`, "TypeError", "Cannot read properties of undefined (reading 'some')"},
		{"boolean content", `{"input":[{"type":"reasoning","summary":[],"content":[{"type":"reasoning_text","text":false}]}]}`, "TypeError", "Cannot read properties of undefined (reading 'some')"},
		{"null child", `{"input":[],"tools":[{"type":"namespace","tools":[null]}]}`, "TypeError", "Cannot read properties of null (reading 'type')"},
		{"string tools", `{"input":[],"tools":"z"}`, "TranslateInputException", "Cannot translate OpenAI Responses tool type 'undefined'."},
		{"number input", `{"input":1}`, "TypeError", "payload.input.flatMap is not a function or its return value is not iterable"},
		{"number item", `{"input":[1]}`, "TypeError", "Cannot use 'in' operator to search for 'caller' in 1"},
		{"string item", `{"input":["hi"]}`, "TypeError", "Cannot use 'in' operator to search for 'caller' in hi"},
		{"array item", `{"input":[[]]}`, "TranslateInputException", "Invalid input item: []"},
		{"nested null", `{"input":[[null]]}`, "TranslateInputException", "Invalid input item: [null]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reading, err := Source.Read(parseObject(t, tc.payload))
			if err == nil {
				for _, turn := range reading.Turns {
					if _, err = turn.ToIR(); err != nil {
						break
					}
				}
			}
			requireError(t, err, tc.class, tc.message)
		})
	}
}

func TestReplayPropertyAccess(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, item, field string }{
		{"turn", "null", "type"},
		{"message", `{"type":"message","content":[null]}`, "type"},
		{"summary", `{"type":"reasoning","summary":[null]}`, "text"},
		{"reasoning", `{"type":"reasoning","summary":[],"content":[null]}`, "text"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			turn, _ := parseObject(t, `{"turn":[`+tc.item+`]}`).Array("turn")
			message := "Cannot read properties of null (reading '" + tc.field + "')"
			_, err := Source.Recognition().CollectCandidates(turn)
			requireError(t, err, "TypeError", message)
			_, err = CollectTextPlacements(turn)
			requireError(t, err, "TypeError", message)
			_, err = ComputeTurnDigest(turn)
			requireError(t, err, "TypeError", message)
		})
	}
	turn := jsonx.NewArray(parseObject(t, `{"type":"message","content":[{"type":"output_text"}]}`))
	got, err := Source.Recognition().CollectCandidates(turn)
	if err != nil || len(got) != 1 || got[0] != "" {
		t.Fatalf("candidates %v, error %v", got, err)
	}
}

func TestSchemaBeforeStreaming(t *testing.T) {
	t.Parallel()
	_, err := HeaderFromIR(ir.Header{Settings: parseObject(t, `{"stream":false,"output_format":{"type":"json_schema"}}`)})
	requireError(t, err, "TranslateInputException", "Cannot translate json_schema response format without a schema.")
}

func TestConversationWireValues(t *testing.T) {
	t.Parallel()
	items := []*jsonx.Object{
		parseObject(t, `{"type":"instruction","content":[{"type":"text","text":1},{"type":"text","text":null}]}`),
		parseObject(t, `{"type":"message","role":"user","content":[{"type":"file","file":{"source_kind":"base64","media_type":null,"data":"a"}},{"type":"image","image":{"source_kind":"base64","media_type":"image/png","data":null}}]}`),
	}
	c, err := ConversationFromIR([]ir.Turn{{Kind: ir.ClientTurn, Items: items}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := common.JSONText(c); got != `{"instructions":"1","input":[{"type":"message","role":"user","content":[{"type":"input_file","file_data":"data:null;base64,a"},{"type":"input_image","image_url":"data:image/png;base64,null"}]}]}` {
		t.Fatal(got)
	}
	for _, part := range []string{`{"type":"image"}`, `{"type":"document","document":{}}`, `{"type":"document","document":{"source":{"source_kind":"content","content":[{"type":"image"}]}}}`} {
		item := parseObject(t, `{"type":"message","role":"user","content":[`+part+`]}`)
		_, err := ConversationFromIR([]ir.Turn{{Kind: ir.ClientTurn, Items: []*jsonx.Object{item}}}, true)
		requireError(t, err, "TypeError", "Cannot read properties of undefined (reading 'source_kind')")
	}
}

func TestReplayPartValues(t *testing.T) {
	t.Parallel()
	for _, item := range []string{`{"type":"message","content":{}}`, `{"type":"reasoning"}`} {
		turn := jsonx.NewArray(parseObject(t, item))
		_, err := ComputeTurnDigest(turn)
		requireError(t, err, "TypeError", "parts is not iterable")
		_, err = Source.Recognition().CollectCandidates(turn)
		requireError(t, err, "TypeError", "parts is not iterable")
	}
	for _, tc := range []struct{ content, digest string }{
		{`[1]`, "5bf4a7c2774add9a"},
		{`[{"type":"output_text"}]`, "abe3983b88e36315"},
	} {
		turn := jsonx.NewArray(parseObject(t, `{"type":"message","role":"assistant","content":`+tc.content+`}`))
		digest, err := ComputeTurnDigest(turn)
		if err != nil || hex.EncodeToString(digest) != tc.digest {
			t.Fatalf("%s: digest %x, %v", tc.content, digest, err)
		}
	}
}

func TestPromptCacheOptionsSpread(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ value, want string }{
		{`[null]`, `{"0":null}`},
		{`"ab"`, `{"0":"a","1":"b"}`},
		{`"😀"`, `{"0":"\ud83d","1":"\ude00"}`},
		{`false`, `{}`},
		{`{"toString":1}`, `{"toString":1}`},
	} {
		s := parseObject(t, `{"prompt_cache_options":`+tc.value+`}`)
		payload, err := SettingsFromIR(s)
		if err != nil {
			t.Fatal(err)
		}
		if got := common.JSONText(payload.Field("prompt_cache_options")); got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.value, got, tc.want)
		}
	}
}

func TestReasoningCarrierRemoval(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ fields, message string }{
		{`"summary":null`, "Cannot read properties of null (reading 'length')"},
		{`"content":[]`, "Cannot read properties of undefined (reading 'length')"},
		{`"summary":[]`, ""},
		{`"summary":[],"content":null`, ""},
		{`"summary":[],"content":[]`, ""},
		{`"summary":{"length":0},"content":""`, ""},
	} {
		item := parseObject(t, `{"type":"reasoning","encrypted_content":"s",`+tc.fields+`}`)
		carriers, err := Source.Recognition().Inspect(jsonx.NewArray(item))
		if err != nil || len(carriers) != 1 {
			t.Fatalf("%s: carriers %v, %v", tc.fields, carriers, err)
		}
		visible, err := carriers[0].WithoutSidecar()
		if tc.message != "" {
			requireError(t, err, "TypeError", tc.message)
		} else if err != nil || common.JSONText(visible) != "[]" {
			t.Fatalf("%s: visible %v, %v", tc.fields, visible, err)
		}
	}
}

func TestReasoningCarrierKeepsVisibleFields(t *testing.T) {
	t.Parallel()
	for _, value := range []string{`false`, `1`, `{}`, `[null]`, `"a"`, `"😀"`, `{"length":1}`, `{"toString":1}`} {
		for _, fields := range []string{`"summary":` + value, `"summary":[],"content":` + value} {
			item := parseObject(t, `{"type":"reasoning","encrypted_content":"s",`+fields+`}`)
			carriers, err := Source.Recognition().Inspect(jsonx.NewArray(item))
			if err != nil || len(carriers) != 1 {
				t.Fatalf("%s: carriers %v, %v", fields, carriers, err)
			}
			visible, err := carriers[0].WithoutSidecar()
			if err != nil {
				t.Fatal(err)
			}
			want := `[{"type":"reasoning",` + fields + `}]`
			if got := common.JSONText(visible); got != want || item.Field("encrypted_content") != "s" {
				t.Fatalf("%s: visible %s, original %s", fields, got, common.JSONText(item))
			}
		}
	}
}

func TestReplayItemWithoutType(t *testing.T) {
	t.Parallel()
	for _, value := range []string{`false`, `1`, `{}`, `[]`, `[null]`, `"a"`, `"😀"`, `{"length":1}`, `{"toString":1}`} {
		turn, _ := parseObject(t, `{"turn":[`+value+`]}`).Array("turn")
		digest, err := ComputeTurnDigest(turn)
		if err != nil || hex.EncodeToString(digest) != "0dd065dd45cfb119" {
			t.Fatalf("%s: digest %x, %v", value, digest, err)
		}
	}
}

func TestNamespaceDescriptionValues(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ parent, want string }{
		{"null", "null\n\nfoo"}, {"false", "false\n\nfoo"}, {"0", "0\n\nfoo"},
		{"{}", "[object Object]\n\nfoo"}, {"[]", "\n\nfoo"}, {`""`, "foo"},
		{`{"toString":1}`, ""},
	} {
		payload := parseObject(t, `{"input":[],"tools":[{"type":"namespace","name":"ns","description":`+tc.parent+`,"tools":[{"type":"function","name":"f","description":"foo"}]}]}`)
		reading, err := ReadRequest(payload)
		if tc.want == "" {
			requireError(t, err, "TypeError", "Cannot convert object to primitive value")
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := reading.Request.Tools[0].Field("description"); got != tc.want {
			t.Errorf("parent %s: got %q, want %q", tc.parent, got, tc.want)
		}
	}
}

func TestTextFormatToChat(t *testing.T) {
	t.Parallel()
	translate := composition.Compose(Source, chat.Target)
	for _, value := range []string{"null", "true", "1", `"f"`, "[]", "{}"} {
		payload := parseObject(t, `{"stream":true,"input":[],"text":{"format":`+value+`}}`)
		trip, err := translate(t.Context(), payload, composition.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if value == "null" {
			if trip.Target.Has("response_format") {
				t.Error("null format was emitted")
			}
		} else if format, ok := trip.Target.Object("response_format"); !ok || format.Len() != 0 {
			t.Errorf("format %s: got %s", value, common.JSONText(trip.Target))
		}
	}
}

func TestDocumentConversionBeforeOpening(t *testing.T) {
	t.Parallel()
	message := parseObject(t, `{"type":"message","role":"user","content":[{"type":"document","document":{"title":5,"source":{"source_kind":"content","content":[{"type":"image","image":{"source_kind":"file","file_id":"x"},"transformations":{"oversized_image":"downsize"}}]}}}]}`)
	_, err := ConversationFromIR([]ir.Turn{{Kind: ir.ClientTurn, Items: []*jsonx.Object{message}}}, true)
	requireError(t, err, "TranslateInputException", "Cannot translate document image transformations to this protocol.")
}

func TestSettingsObjectSpread(t *testing.T) {
	s := parseObject(t, `{"metadata":["x"],"logprobs":1,"prompt_cache_options":"ab"}`)
	for _, write := range []func(*jsonx.Object) (*jsonx.Object, error){SettingsFromIR, chat.SettingsFromIR} {
		p, err := write(s)
		if err != nil {
			t.Fatal(err)
		}
		metadata, ok := p.Object("metadata")
		opts, _ := p.Object("prompt_cache_options")
		if !ok || metadata.Field("0") != "x" || opts.Field("1") != "b" {
			t.Fatal(common.JSONText(p))
		}
		if p.Has("include") && ir.ValueAt(p, ir.Path{"include", 0}) != logprobsInclude {
			t.Fatal(common.JSONText(p))
		}
	}
	out, err := settingsToIR(parseObject(t, `{"text":{"format":{"type":"json_schema","json_schema":["x"]}}}`))
	if err != nil || ir.ValueAt(out, ir.Path{"output_format", "0"}) != "x" {
		t.Fatal(out, err)
	}
}

func TestSelectorNameAndEmptyLogprobs(t *testing.T) {
	d := declarations{tools: []*jsonx.Object{parseObject(t, `{"type":"function","name":"f","namespace":"ns"}`)}}
	s := parseObject(t, `{"type":"function","name":["ns.f"]}`)
	got, err := d.selection(s)
	if err != nil || got != s {
		t.Fatal(got, err)
	}
	if err := new(readPart).logprobs("", false); err != nil {
		t.Fatal(err)
	}
}

func TestFormatAndUndefinedFields(t *testing.T) {
	s, err := settingsToIR(parseObject(t, `{"input":[],"text":{"format":{"type":"json_schema","json_schema":"ab"}}}`))
	if err != nil || common.JSONText(s.Field("output_format")) != `{"type":"json_schema"}` {
		t.Fatal(s, err)
	}
	_, err = SettingsFromIR(parseObject(t, `{"output_format":null,"verbosity":"high"}`))
	requireError(t, err, "TypeError", "Cannot read properties of null (reading 'type')")
	item := parseObject(t, `{"type":"tool_result","tool_kind":"custom"}`)
	item.Define("is_error", jsonx.Undefined)
	_, err = writeClientItem(item)
	requireError(t, err, "TypeError", "output is not iterable")
	item.Set("output", "ok")
	out, err := writeClientItem(item)
	if err != nil || out.Has("status") || out.Field("output") != "ok" {
		t.Fatal(out, err)
	}
	format := parseObject(t, `{"type":"json_schema"}`)
	format.Define("schema", jsonx.Undefined)
	_, err = formatFromIR(format)
	if err == nil || err.Error() != "Cannot translate json_schema response format without a schema." {
		t.Fatal(err)
	}
	params := parseObject(t, `{"type":"object"}`)
	params.Define("properties", jsonx.Undefined)
	v, err := normalizeParameters(params)
	if err != nil || common.JSONText(v) != `{"type":"object","properties":{}}` {
		t.Fatal(v, err)
	}
}

func TestLazyInputDiagnostic(t *testing.T) {
	lazy := jsonx.NewText(jsonx.BlobChunk(jsonx.BlobRef{FileKey: "text", Encoding: jsonx.BlobUTF8, TextByteLength: 1}))
	item := jsonx.NewObject(jsonx.M("type", "bad"), jsonx.M("content", jsonx.NewArray(lazy, jsonx.NewObject(jsonx.M("text", lazy)))))
	reading, err := Source.Read(jsonx.NewObject(jsonx.M("input", jsonx.NewArray(item))))
	if err != nil {
		t.Fatal(err)
	}
	_, err = reading.Turns[0].ToIR()
	requireError(t, err, "TranslateInputException", `Invalid input item: {"type":"bad","content":["<lazy-text>",{"text":"<lazy-text>"}]}`)
}

func TestSourceEchoesCallableTools(t *testing.T) {
	payload := parseObject(t, `{"tools":[{"type":"image_generation"},{"type":"custom","name":"c"},{"type":"namespace","tools":[]},{"type":"function","extra":true}],"tool_choice":"required"}`)
	records := func(yield func(ir.Record, error) bool) {
		if yield(ir.Write{Kind: ir.Assign, Path: ir.Path{"model"}, Value: "m"}, nil) {
			yield(ir.Start{}, nil)
		}
	}
	for _, want := range []string{`[{"type":"custom","name":"c"},{"type":"namespace","tools":[]},{"type":"function","extra":true}]`, ""} {
		count := 0
		for frame, err := range Source.WriteEvents(payload, records, nil, composition.Options{}) {
			if err != nil {
				t.Fatal(err)
			}
			snapshot, _ := frame.Event.Object("response")
			tools, ok := snapshot.Array("tools")
			if snapshot.Field("tool_choice") != "required" || ok != (want != "") || (ok && common.JSONText(tools) != want) {
				t.Fatal(common.JSONText(snapshot))
			}
			count++
			if count == 2 {
				break
			}
		}
		if count != 2 {
			t.Fatalf("got %d snapshots", count)
		}
		tools, _ := payload.Array("tools")
		payload.Set("tools", jsonx.NewArray(tools.At(0)))
	}
}
