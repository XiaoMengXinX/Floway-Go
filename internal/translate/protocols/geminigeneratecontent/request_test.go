package geminigeneratecontent

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
)

func parseObject(t *testing.T, text string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return v.(*jsonx.Object)
}

func TestRequestErrors(t *testing.T) {
	for _, tc := range []struct{ name, payload, class, message string }{
		{"system before settings", `{"systemInstruction":{"parts":[null]},"generationConfig":{"responseModalities":["IMAGE"]}}`, "TypeError", "Cannot read properties of null (reading 'text')"},
		{"modalities", `{"generationConfig":{"responseModalities":false}}`, "TypeError", "((intermediate value) ?? []).some is not a function"},
		{"string modalities", `{"generationConfig":{"responseModalities":"IMAGE"}}`, "TypeError", "((intermediate value) ?? []).some is not a function"},
		{"stop sequences", `{"generationConfig":{"stopSequences":false}}`, "TypeError", "config.stopSequences is not iterable"},
		{"schema type", `{"generationConfig":{"responseSchema":{"type":{"toString":1}}}}`, "TypeError", "Cannot convert object to primitive value"},
		{"inline data", `{"contents":[{"parts":[{"inlineData":false}]}]}`, "TranslateInputException", "Expected inline data."},
		{"missing mime", `{"contents":[{"parts":[{"inlineData":{"data":"YQ=="}}]}]}`, "TypeError", "Cannot read properties of undefined (reading 'toLowerCase')"},
		{"null mime", `{"contents":[{"parts":[{"inlineData":{"mimeType":null,"data":"YQ=="}}]}]}`, "TypeError", "Cannot read properties of null (reading 'toLowerCase')"},
		{"numeric mime", `{"contents":[{"parts":[{"inlineData":{"mimeType":1,"data":"YQ=="}}]}]}`, "TypeError", "value.toLowerCase is not a function"},
		{"attachment mime", `{"contents":[{"parts":[{"functionResponse":{"response":{},"parts":[{"inlineData":{"data":"YQ=="}}]}}]}]}`, "TypeError", "Cannot read properties of undefined (reading 'toLowerCase')"},
		{"tools", `{"tools":{}}`, "TypeError", "(payload.tools ?? []).flatMap is not a function"},
		{"contents", `{"contents":1}`, "TypeError", "contents is not iterable"},
		{"system parts", `{"systemInstruction":{"parts":1}}`, "TypeError", "content?.parts?.map is not a function"},
		{"model parts object", `{"contents":[{"role":"model","parts":{}}]}`, "TypeError", "parts is not iterable"},
		{"model parts string", `{"contents":[{"role":"model","parts":"hi"}]}`, "Error", "Gemini generateContent part has no recognized content. Keys present: 0."},
		{"user parts string", `{"contents":[{"role":"user","parts":"hi"}]}`, "TypeError", "(content.parts ?? []).forEach is not a function"},
		{"property order", `{"generationConfig":{"responseSchema":{"type":"OBJECT","properties":{"a":{"type":"STRING"},"b":{"type":"INTEGER"}},"propertyOrdering":{}}}}`, "TypeError", "(propertyOrdering ?? []) is not iterable"},
		{"union", `{"generationConfig":{"responseSchema":{"type":"OBJECT","anyOf":{}}}}`, "TypeError", "anyOf.map is not a function"},
		{"content", `{"contents":[null]}`, "TypeError", "Cannot read properties of null (reading 'role')"},
		{"declaration", `{"tools":[{"functionDeclarations":[null]}]}`, "TypeError", "Cannot read properties of null (reading 'parameters')"},
		{"model parts", `{"contents":[{"role":"model","parts":null}]}`, "TypeError", "Cannot read properties of null (reading 'length')"},
		{"model classification", `{"contents":[{"role":"model","parts":[{"fileData":{}},{"other":true}]}]}`, "Error", "Gemini generateContent part has no recognized content. Keys present: other."},
		{"user conversion", `{"contents":[{"parts":[{"fileData":{}},{"other":true}]}]}`, "TranslateInputException", `"file_data" parts are not supported in user content.`},
		{"role", `{"contents":[{"role":"a\"b"}]}`, "TranslateInputException", `"a"b" is not a supported content role.`},
		{"part", `{"contents":[{"parts":[null]}]}`, "TypeError", "Cannot read properties of null (reading 'text')"},
		{"string indices", `{"contents":[{"parts":["a😃"]}]}`, "Error", "Gemini generateContent part has no recognized content. Keys present: 0, 1, 2."},
		{"function call", `{"contents":[{"role":"model","parts":[{"functionCall":null}]}]}`, "TypeError", "Cannot read properties of null (reading 'id')"},
		{"response", `{"contents":[{"parts":[{"functionResponse":null}]}]}`, "TypeError", "Cannot read properties of null (reading 'name')"},
		{"response parts", `{"contents":[{"parts":[{"functionResponse":{"parts":null}}]}]}`, "TypeError", "Cannot read properties of null (reading 'map')"},
		{"attachment", `{"contents":[{"parts":[{"functionResponse":{"parts":[{}]}}]}]}`, "TypeError", "Cannot read properties of undefined (reading 'mimeType')"},
		{"both schemas", `{"generationConfig":{"responseSchema":false,"responseJsonSchema":true}}`, "TranslateInputException", "Gemini responseSchema and responseJsonSchema are mutually exclusive."},
		{"null properties", `{"generationConfig":{"responseSchema":{"properties":null}}}`, "TypeError", "Cannot convert undefined or null to object"},
		{"null items", `{"generationConfig":{"responseSchema":{"items":null}}}`, "TypeError", "Cannot destructure property 'type' of 'schema' as it is null."},
		{"null union", `{"generationConfig":{"responseSchema":{"anyOf":null}}}`, "TypeError", "Cannot read properties of null (reading 'map')"},
		{"order before null properties", `{"generationConfig":{"responseSchema":{"properties":null,"propertyOrdering":false}}}`, "TypeError", "(propertyOrdering ?? []) is not iterable"},
		{"child before type", `{"generationConfig":{"responseSchema":{"properties":{"a":null},"type":{"toString":1}}}}`, "TypeError", "Cannot destructure property 'type' of 'schema' as it is null."},
		{"response parts boolean", `{"contents":[{"parts":[{"functionResponse":{"name":"f","response":{},"parts":false}}]}]}`, "TypeError", "response.parts.map is not a function or its return value is not iterable"},
		{"response parts object", `{"contents":[{"parts":[{"functionResponse":{"parts":{"length":0}}}]}]}`, "TypeError", "response.parts.map is not a function or its return value is not iterable"},
		{"response parts string", `{"contents":[{"parts":[{"functionResponse":{"parts":""}}]}]}`, "TypeError", "response.parts.map is not a function or its return value is not iterable"},
		{"user indexed parts", `{"contents":[{"role":"user","parts":{"length":1,"0":{"text":"a"}}}]}`, "TypeError", "(content.parts ?? []).forEach is not a function"},
		{"function zero length", `{"contents":[{"role":"function","parts":{"length":0}}]}`, "TranslateInputException", `"function" is not a supported content role.`},
		{"allowed object", `{"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":{"length":1}}}}`, "TypeError", "object is not iterable (cannot read property Symbol(Symbol.iterator))"},
		{"allowed string length", `{"toolConfig":{"functionCallingConfig":{"mode":"VALIDATED","allowedFunctionNames":{"length":"1"}}}}`, "TypeError", "object is not iterable (cannot read property Symbol(Symbol.iterator))"},
		{"allowed invalid length", `{"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":{"length":{"toString":1}}}}}`, "TypeError", "Cannot convert object to primitive value"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reading, err := Source.Read(parseObject(t, tc.payload))
			if err == nil {
				for _, slot := range reading.Turns {
					if _, err = slot.ToIR(); err != nil {
						break
					}
				}
			}
			if err == nil || testvec.ErrorName(err) != tc.class || err.Error() != tc.message {
				t.Fatalf("got %T %v, want %s %s", err, err, tc.class, tc.message)
			}
		})
	}
}

func TestRequestStringIteration(t *testing.T) {
	t.Parallel()
	r, err := Source.Read(parseObject(t, `{
		"generationConfig":{"stopSequences":"a😀a","responseSchema":{"type":["STRING"]}},
		"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":"a😀a"}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := common.JSONText(r.Request.Settings.Field("stop")); got != `["a","😀","a"]` {
		t.Errorf("stop %s", got)
	}
	if got := common.JSONText(r.Request.ToolChoice); got != `{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":"a"},{"type":"function","name":"😀"}]}` {
		t.Errorf("tool choice %s", got)
	}
	if got := ir.ValueAt(r.Request.Settings, ir.Path{"output_format", "schema", "type"}); got != "string" {
		t.Errorf("schema type %v", got)
	}
}

func TestRequestUndefinedFields(t *testing.T) {
	t.Parallel()
	payload := parseObject(t, `{
		"generationConfig":{"responseSchema":{"type":"OBJECT","properties":{"x":false},"propertyOrdering":[1],"anyOf":[true]}},
		"tools":[{}],"toolConfig":{"functionCallingConfig":{"mode":"ANY","allowedFunctionNames":[1,1]}},
		"contents":[{"parts":[{"text":"ok"}]},{"role":"model","parts":[{"functionCall":{"name":"f"}}]}]
	}`)
	for _, path := range []ir.Path{
		{"generationConfig", "responseJsonSchema"}, {"generationConfig", "responseSchema", "minLength"},
		{"tools", 0, "googleSearch"}, {"contents", 0, "parts", 0, "fileData"}, {"contents", 1, "parts", 0, "functionCall", "args"},
	} {
		parent := ir.ValueAt(payload, path[:len(path)-1]).(*jsonx.Object)
		parent.Define(path[len(path)-1].(string), jsonx.Undefined)
	}
	r, err := Source.Read(payload)
	if err != nil {
		t.Fatal(err)
	}
	if got := common.JSONText(ir.ValueAt(r.Request.Settings, ir.Path{"output_format", "schema"})); got != `{"type":"object","properties":{"x":{}},"anyOf":[{}]}` {
		t.Error(got)
	}
	if got := common.JSONText(r.Request.ToolChoice); got != `{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":1}]}` {
		t.Error(got)
	}
	for i, want := range []string{`{"type":"message","role":"user","content":[{"type":"text","text":"ok"}]}`, `{"type":"function_call","name":"f"}`} {
		turns, err := r.Turns[i].ToIR()
		if err != nil {
			t.Fatal(err)
		}
		if got := common.JSONText(turns[0].Items[0]); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

func TestNonFiniteThinkingBudget(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"1e400", "-1e400"} {
		r, err := Source.Read(parseObject(t, `{"generationConfig":{"thinkingConfig":{"thinkingBudget":`+raw+`}}}`))
		if err != nil {
			t.Fatal(err)
		}
		if got := common.JSONText(r.Request.Settings); got != `{"stream":true}` {
			t.Errorf("%s: %s", raw, got)
		}
	}
}

func TestToolSchemaBranches(t *testing.T) {
	for _, tc := range []struct{ name, schema, want string }{
		{"missing type", `{"type":"OBJECT","anyOf":[{"properties":{"q":{"type":"STRING"}}}]}`, `{"anyOf":[{"properties":{"q":{"type":"string"}}}]}`},
		{"retained order", `{"type":"OBJECT","nullable":true,"properties":{"1":{},"z":{}},"propertyOrdering":["z"]}`, `{"anyOf":[{"type":"object","properties":{"z":{},"1":{}}},{"type":"null"}]}`},
		{"merged properties", `{"type":"OBJECT","properties":{"1":{},"2":{},"z":{"properties":{"a":{},"b":{}}}},"propertyOrdering":["z","2"],"__proto__":{},"anyOf":[{"type":"OBJECT","properties":{"z":{"properties":{"b":{},"a":{}}},"__proto__":{}}}]}`, `{"anyOf":[{"type":"object","properties":{"1":{},"2":{},"z":{"properties":{"a":{},"b":{}}}}}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r, err := Source.Read(parseObject(t, `{"tools":[{"functionDeclarations":[{"name":"f","parameters":`+tc.schema+`}]}]}`))
			if err != nil {
				t.Fatal(err)
			}
			w, err := Target.Write(r.Request, nil, composition.Options{})
			if err != nil {
				t.Fatal(err)
			}
			args := ir.ValueAt(w.Payload, ir.Path{"tools", 0, "functionDeclarations", 0, "parametersJsonSchema", "properties", "arguments"})
			if got := common.JSONText(args); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestRequestEmptyMediaType(t *testing.T) {
	t.Parallel()
	item := parseObject(t, `{"type":"message","role":"user","content":[{"type":"image","image":{"source_kind":"base64","data":"x","media_type":""}},{"type":"audio","audio":{"data":"x","media_type":""}},{"type":"file","file":{"source_kind":"base64","data":"x"}}]}`)
	header := ir.Header{Settings: parseObject(t, `{"stream":true}`)}
	req, err := Target.Write(header, []ir.Turn{{Kind: ir.ClientTurn, Items: []*jsonx.Object{item}}}, composition.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"", "", "application/octet-stream"} {
		if got := ir.ValueAt(req.Payload, ir.Path{"contents", 0, "parts", i, "inlineData", "mimeType"}); got != want {
			t.Errorf("part %d MIME type = %v, want %q", i, got, want)
		}
	}
}

func TestRequestCollectionShapes(t *testing.T) {
	t.Parallel()
	r, err := Source.Read(parseObject(t, `{
		"contents":"hi",
		"tools":[{"functionDeclarations":{"name":"f"}},{"functionDeclarations":false}],
		"generationConfig":{"responseSchema":{"properties":{"a":{},"b":{}},"propertyOrdering":"ba"}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Request.Tools) != 2 || common.JSONText(r.Request.Tools[0]) != `{"type":"function","name":"f"}` || common.JSONText(r.Request.Tools[1]) != `{"type":"function"}` {
		t.Fatalf("tools %v", r.Request.Tools)
	}
	if props := ir.ValueAt(r.Request.Settings, ir.Path{"output_format", "schema", "properties"}); common.JSONText(props) != `{"b":{},"a":{}}` {
		t.Fatalf("properties %s", common.JSONText(props))
	}
	turns, err := r.Turns[0].ToIR()
	if err != nil || len(turns) != 1 || len(turns[0].Items) != 2 {
		t.Fatalf("turns %v, error %v", turns, err)
	}
	for _, item := range turns[0].Items {
		if got := common.JSONText(item); got != `{"type":"message","role":"user","content":[]}` {
			t.Error(got)
		}
	}
}

func TestTargetRequestTypeErrors(t *testing.T) {
	const missingKind = "Cannot read properties of undefined (reading 'source_kind')"
	for _, tc := range []struct {
		kind       ir.TurnKind
		item, want string
	}{
		{ir.ClientTurn, `{"type":"instruction","content":[{"type":"text","text":1}]}`, "Cannot read properties of undefined (reading 'some')"},
		{ir.ClientTurn, `{"type":"message","role":"system","content":[{"type":"text","text":null}]}`, "Cannot read properties of null (reading 'chunks')"},
		{ir.ClientTurn, `{"type":"message","role":"user","content":[{"type":"image"}]}`, missingKind},
		{ir.ClientTurn, `{"type":"message","role":"user","content":[{"type":"image","image":{"source_kind":"url"}}]}`, "Cannot read properties of undefined (reading 'chunks')"},
		{ir.ClientTurn, `{"type":"message","role":"user","content":[{"type":"document","document":{}}]}`, missingKind},
		{ir.ClientTurn, `{"type":"message","role":"user","content":[{"type":"document","document":{"source":{"source_kind":"content","content":[{"type":"image"}]}}}]}`, missingKind},
		{ir.AssistantTurn, `{"type":"function_call","name":"f","call_id":"c","arguments":null}`, "Cannot read properties of null (reading 'trim')"},
		{ir.AssistantTurn, `{"type":"function_call","name":"f","call_id":"c","arguments":0}`, "argumentsJson.trim is not a function"},
		{ir.AssistantTurn, `{"type":"function_call","name":"f","call_id":"c","arguments":false}`, "argumentsJson.trim is not a function"},
		{ir.AssistantTurn, `{"type":"function_call","name":"f","call_id":"c","arguments":{}}`, "argumentsJson.trim is not a function"},
	} {
		t.Run(tc.item, func(t *testing.T) {
			t.Parallel()
			header := ir.Header{Settings: parseObject(t, `{"stream":true}`)}
			turn := ir.Turn{Kind: tc.kind, Items: []*jsonx.Object{parseObject(t, tc.item)}}
			_, err := Target.Write(header, []ir.Turn{turn}, composition.Options{})
			if err == nil || testvec.ErrorName(err) != "TypeError" || err.Error() != tc.want {
				t.Fatalf("got %T %v, want TypeError %s", err, err, tc.want)
			}
		})
	}
}

func TestModelZeroLengthParts(t *testing.T) {
	t.Parallel()
	payload := parseObject(t, `{"contents":[{"role":"model","parts":{"length":0}}]}`)
	reading, err := Source.Read(payload)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Source.Recognition().Inspect(reading.Turns[0].Assistant.Turn)
	if err == nil || testvec.ErrorName(err) != "TypeError" || err.Error() != "nativeParts?.flatMap is not a function" {
		t.Fatalf("unexpected recognition error: %v", err)
	}
}

func TestInvalidPropertyNameAtSerialization(t *testing.T) {
	t.Parallel()
	payload := parseObject(t, `{"generationConfig":{"responseSchema":{"type":"OBJECT","properties":{"1":{"type":"STRING"},"a":{}},"propertyOrdering":[1,"a"]}}}`)
	reading, err := Source.Read(payload)
	if err != nil {
		t.Fatal(err)
	}
	req, err := Target.Write(reading.Request, nil, composition.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if typ := ir.ValueAt(req.Payload, ir.Path{"generationConfig", "responseJsonSchema", "properties", "1", "type"}); typ != "string" {
		t.Fatalf("property type %v", typ)
	}
	_, err = jsonx.Encode(req.Payload)
	if err == nil || testvec.ErrorName(err) != "TypeError" || err.Error() != "1 is not a valid property name" {
		t.Fatalf("unexpected serialization error: %v", err)
	}
}

func TestCallAndResponseWireIDs(t *testing.T) {
	t.Parallel()
	header := ir.Header{Settings: parseObject(t, `{"stream":true}`)}
	for _, id := range []jsonx.Value{false, jsonx.Int(0), jsonx.Int(1)} {
		call := parseObject(t, `{"type":"function_call","name":"f","arguments":"{}"}`)
		result := parseObject(t, `{"type":"tool_result","output":"ok"}`)
		call.Set("call_id", id)
		result.Set("call_id", id)
		req, err := Target.Write(header, []ir.Turn{
			{Kind: ir.AssistantTurn, Items: []*jsonx.Object{call}},
			{Kind: ir.ClientTurn, Items: []*jsonx.Object{result}},
		}, composition.Options{})
		if err != nil {
			t.Fatal(err)
		}
		for i, key := range []string{"functionCall", "functionResponse"} {
			if got := ir.ValueAt(req.Payload, ir.Path{"contents", i, "parts", 0, key, "id"}); got != id {
				t.Errorf("%s id = %v, want %v", key, got, id)
			}
		}
	}
}

func TestAudioMediaTypeValues(t *testing.T) {
	t.Parallel()
	item := parseObject(t, `{"type":"message","role":"user","content":[{"type":"audio","audio":{"data":"AA=="}},{"type":"audio","audio":{"media_type":{},"data":"AA=="}}]}`)
	audio := ir.ValueAt(item, ir.Path{"content", 0, "audio"}).(*jsonx.Object)
	audio.Set("media_type", common.NativeFunction("Object"))
	header := ir.Header{Settings: parseObject(t, `{"stream":true}`)}
	req, err := Target.Write(header, []ir.Turn{{Kind: ir.ClientTurn, Items: []*jsonx.Object{item}}}, composition.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := common.JSONText(ir.ValueAt(req.Payload, ir.Path{"contents", 0, "parts"})); got != `[{"inlineData":{"data":"AA=="}},{"inlineData":{"mimeType":{},"data":"AA=="}}]` {
		t.Error(got)
	}
}

func TestInlineMediaTypeCase(t *testing.T) {
	t.Parallel()
	for mediaType, kind := range map[string]string{
		"AUDIO/OGG": "audio",
		// JavaScript lowercases U+0130 to two characters.
		"AUDİO/wav": "file",
	} {
		data := jsonx.NewObject(jsonx.M("mimeType", mediaType), jsonx.M("data", "AA=="))
		part, err := inlinePart(jsonx.NewObject(jsonx.M("inlineData", data)), false)
		if err != nil {
			t.Fatal(err)
		}
		if got := part.Field("type"); got != kind {
			t.Errorf("%s: got %v, want %s", mediaType, got, kind)
		}
	}
}

func TestDocumentConversionBeforeOpening(t *testing.T) {
	t.Parallel()
	part := parseObject(t, `{"type":"document","document":{"title":5,"source":{"source_kind":"media","media":{"source_kind":"file","file_id":"x"}}}}`)
	message := jsonx.NewObject(jsonx.M("type", "message"), jsonx.M("role", "user"), jsonx.M("content", jsonx.NewArray(part)))
	header := ir.Header{Settings: parseObject(t, `{"stream":true}`)}
	_, err := PayloadFromIR(header, []ir.Turn{{Kind: ir.ClientTurn, Items: []*jsonx.Object{message}}}, nil, false)
	if err == nil || testvec.ErrorName(err) != "TranslateInputException" || err.Error() != "Cannot translate a file id reference to Gemini GenerateContent; send the content inline or by URL." {
		t.Fatalf("got %T %v", err, err)
	}
}

func TestFalsyFunctionResponseAttachments(t *testing.T) {
	for _, val := range []string{"false", "0", `""`} {
		content := parseObject(t, `{"parts":[{"functionResponse":{"name":"f","response":{},"parts":[{"inlineData":`+val+`}]}}]}`)
		items, err := userParts(content)
		if err != nil {
			t.Errorf("%s: %v", val, err)
			continue
		}
		if got := common.JSONText(ir.ValueAt(items[0], ir.Path{"output", 1})); got != `{"type":"file","file":{"source_kind":"base64"}}` {
			t.Errorf("%s: got %s", val, got)
		}
	}
}

func TestFunctionCallSignaturePolicy(t *testing.T) {
	header := ir.Header{Settings: parseObject(t, `{"stream":true}`)}
	for _, omit := range []bool{false, true} {
		first := parseObject(t, `{"type":"function_call","name":"f","call_id":"a","arguments":"{}"}`)
		second := parseObject(t, `{"type":"function_call","name":"f","call_id":"b","arguments":"{}"}`)
		req, err := Target.Write(header, []ir.Turn{{Kind: ir.AssistantTurn, Items: []*jsonx.Object{first, second}}}, composition.Options{OmitGeminiThoughtSignatureSentinel: omit})
		if err != nil {
			t.Fatal(err)
		}
		for i := range 2 {
			part := ir.ValueAt(req.Payload, ir.Path{"contents", 0, "parts", i}).(*jsonx.Object)
			if !part.Has("functionCall") || part.Has("thoughtSignature") != (!omit && i == 0) {
				t.Fatalf("omit %t part %d: %v", omit, i, part)
			}
		}
	}
}
