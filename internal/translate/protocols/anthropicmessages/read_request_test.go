package anthropicmessages

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	tt "github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

func registerReadRequestVectors(handlers testvec.Handlers) {
	handlers["readAnthropicMessagesRequest"] = testReadRequest
	handlers["partitionAnthropicMessagesTurns"] = func(c *testvec.Case) {
		messages := testvec.Arg[*jsonx.Array](c, 0)
		turns, err := partitionTurns(messages)
		result := jsonx.NewArray()
		index := 0
		for _, turn := range turns {
			for _, item := range turn.items.All() {
				if item != messages.At(index) {
					c.Fatalf("message %d lost identity", index)
				}
				index++
			}
			result.Append(jsonx.NewObject(jsonx.M("role", string(turn.role)), jsonx.M("items", turn.items)))
		}
		c.Check(result, err)
	}
	registerRoundtripVectors(handlers)
}

func testReadRequest(c *testvec.Case) {
	reading, err := Source.Read(testvec.Arg[*jsonx.Object](c, 0))
	if err != nil {
		c.Check(nil, err)
		return
	}
	slots := jsonx.NewArray()
	for _, slot := range reading.Turns {
		item := jsonx.NewObject(jsonx.M("kind", "client"))
		turns, err := slot.ToIR()
		if err != nil {
			item.Set("error", jsonx.NewObject(jsonx.M("name", testvec.ErrorName(err)), jsonx.M("message", err.Error())))
		} else {
			item.Set("irTurns", tt.TurnsValue(turns))
		}
		if assistant := slot.Assistant; assistant != nil {
			ids, err := assistant.CallIDs()
			if err != nil {
				c.Fatal(err)
			}
			item.Set("kind", "assistant")
			item.Set("assistantTurn", assistant.Turn)
			item.Set("callIds", jsonx.NewArray(ids...))
		}
		slots.Append(item)
	}
	c.Check(jsonx.NewObject(jsonx.M("request", tt.HeaderValue(reading.Request)), jsonx.M("turns", slots)), nil)
}

func TestSourceReading(t *testing.T) {
	t.Parallel()
	if Source.Name() != roundtrip.AnthropicMessages {
		t.Fatalf("protocol name = %q", Source.Name())
	}
	payload, err := jsonx.Parse(`{"tools":[{"name":"a","input_schema":{}}],"stop_sequences":[],"messages":[{"role":"assistant","content":[{"type":"tool_use"},{"type":"unknown"}]}]}`)
	if err != nil {
		t.Fatal(err)
	}
	request := payload.(*jsonx.Object)
	reading, err := Source.Read(request)
	if err != nil {
		t.Fatal(err)
	}
	tools, _ := request.Array("tools")
	if reading.Request.Tools[0].Field("parameters") != tools.At(0).(*jsonx.Object).Field("input_schema") {
		t.Error("tool schema lost identity")
	}
	if reading.Request.Settings.Field("stop") == request.Field("stop_sequences") {
		t.Error("stop sequences share the array with the wire request")
	}
	slot := reading.Turns[0]
	ids, err := slot.Assistant.CallIDs()
	if err != nil || len(ids) != 1 || ids[0] != jsonx.Undefined {
		t.Fatalf("call IDs = %v, err = %v", ids, err)
	}
	if _, err := slot.ToIR(); err == nil {
		t.Error("expected conversion of unknown block to fail")
	}
}

func TestSourceInvalidMessages(t *testing.T) {
	t.Parallel()
	_, err := Source.Read(jsonx.NewObject())
	if err == nil || testvec.ErrorName(err) != "TypeError" || err.Error() != "messages is not iterable" {
		t.Fatalf("missing messages: %v", err)
	}
	for _, role := range []string{"user", "assistant"} {
		message := jsonx.NewObject(jsonx.M("role", role), jsonx.M("content", nil))
		reading, err := Source.Read(jsonx.NewObject(jsonx.M("messages", jsonx.NewArray(message))))
		if err != nil {
			t.Fatal(err)
		}
		_, err = reading.Turns[0].ToIR()
		if err == nil || testvec.ErrorName(err) != "TypeError" || err.Error() != "Cannot read properties of null (reading 'entries')" {
			t.Errorf("%s null content: %v", role, err)
		}
	}
}

func TestSourceRequestShapes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ field, kind, message string }{
		{`"tools":{}`, "TypeError", "(payload.tools ?? []).filter is not a function"},
		{`"tool_choice":"auto"`, "TypeError", "Cannot use 'in' operator to search for 'disable_parallel_tool_use' in auto"},
		{`"tool_choice":[]`, "TranslateInputException", "Anthropic Messages tool_choice names an undeclared tool: undefined"},
		{`"stop_sequences":{}`, "TypeError", "payload.stop_sequences is not iterable"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			t.Parallel()
			_, err := Source.Read(parsedObject(t, `{"messages":[],`+tc.field+`}`))
			checkError(t, err, tc.kind, tc.message)
		})
	}
	reading, err := Source.Read(parsedObject(t, `{"messages":"","stop_sequences":"x🌐"}`))
	if err != nil || len(reading.Turns) != 0 || !jsonx.Equal(reading.Request.Settings.Field("stop"), jsonx.NewArray("x", "🌐")) {
		t.Fatalf("reading %v, err %v", reading, err)
	}
}

func TestSourceDeferredErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ messages, kind, message string }{
		{`"x"`, "TranslateInputException", "messages.0.role: role 'undefined' is not supported on this model"},
		{`[{"role":"assistant","content":[{"type":"thinking"}]}]`, "TypeError", "Cannot read properties of undefined (reading 'chunks')"},
		{`[{"role":"user","content":[{"type":"document","source":{"type":"content"}}]}]`, "TypeError", "Cannot read properties of undefined (reading 'map')"},
		{`[{"role":"user","content":[{"type":"document","source":{"type":"content","content":{}}}]}]`, "TypeError", "native.content.map is not a function"},
		{`[{"role":"user","content":[{"type":"document","source":{"type":"content","content":[null]}}]}]`, "TypeError", "Cannot read properties of null (reading 'cache_control')"},
	} {
		t.Run(tc.messages, func(t *testing.T) {
			t.Parallel()
			reading, err := Source.Read(parsedObject(t, `{"messages":`+tc.messages+`}`))
			if err != nil || len(reading.Turns) != 1 {
				t.Fatalf("reading %v, err %v", reading, err)
			}
			_, err = reading.Turns[0].ToIR()
			checkError(t, err, tc.kind, tc.message)
		})
	}
}

func TestSourceUnknownDocument(t *testing.T) {
	t.Parallel()
	reading, err := Source.Read(parsedObject(t, `{"messages":[{"role":"user","content":[{"type":"document","source":{"type":"bad"}}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	turns, err := reading.Turns[0].ToIR()
	if err != nil {
		t.Fatal(err)
	}
	content, _ := turns[0].Items[0].Array("content")
	if !jsonx.Equal(content.At(0), parsedObject(t, `{"type":"document","document":{}}`)) {
		t.Fatalf("part %v", content.At(0))
	}
}

func TestSourceThinkingValue(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"7", "false", "{}", "[]"} {
		reading, err := Source.Read(parsedObject(t, `{"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":`+raw+`}]}]}`))
		if err != nil {
			t.Fatal(err)
		}
		_, err = reading.Turns[0].ToIR()
		checkError(t, err, "TypeError", "Cannot read properties of undefined (reading 'some')")
	}
}

func TestSourceSettingsOrderAndUndefined(t *testing.T) {
	t.Parallel()
	_, err := Source.Read(parsedObject(t, `{"messages":[],"metadata":{"z":1},"stop_sequences":1}`))
	checkError(t, err, "TranslateInputException", "Cannot translate Anthropic Messages metadata field 'z' to a string metadata value.")
	payload := parsedObject(t, `{"messages":[],"metadata":{}}`)
	metadata, _ := payload.Object("metadata")
	metadata.Define("x", jsonx.Undefined)
	choice := parsedObject(t, `{"type":"auto"}`)
	choice.Define("disable_parallel_tool_use", jsonx.Undefined)
	for _, v := range []any{jsonx.Undefined, choice} {
		payload.Define("tool_choice", v)
		reading, err := Source.Read(payload)
		if err != nil {
			t.Fatal(err)
		}
		if !jsonx.Equal(reading.Request.Settings, parsedObject(t, `{"stream":false}`)) || v == jsonx.Undefined && reading.Request.ToolChoice != nil {
			t.Fatalf("header %+v", reading.Request)
		}
	}
}

func TestSourceThinkingChunks(t *testing.T) {
	t.Parallel()
	for _, chunks := range []string{"[]", "1"} {
		reading, err := Source.Read(parsedObject(t, `{"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":{"chunks":`+chunks+`}}]}]}`))
		if err != nil {
			t.Fatal(err)
		}
		turns, err := reading.Turns[0].ToIR()
		if chunks == "1" {
			checkError(t, err, "TypeError", "value.chunks.some is not a function")
		} else if err != nil || len(turns) != 0 {
			t.Fatalf("turns %v, error %v", turns, err)
		}
	}
}
