package lowering_test

import (
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/lowering"
)

func parseLoweringValue(t *testing.T, text string) any {
	t.Helper()
	v, err := jsonx.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func newResponsesRestorer(t *testing.T) lowering.StreamRestorer {
	t.Helper()
	payload := parseLoweringValue(t, `{"tools":[{"type":"custom","name":"foo"}]}`).(*jsonx.Object)
	tools, err := lowering.LowerResponsesCustomTools(payload)
	if err != nil {
		t.Fatal(err)
	}
	return tools.NewStreamRestorer(func() string { return "new-id" }, logger)
}

func encodeLowering(t *testing.T, v any) string {
	t.Helper()
	if events, ok := v.([]*jsonx.Object); ok {
		array := jsonx.NewArray()
		for _, event := range events {
			array.Append(event)
		}
		v = array
	}
	b, err := jsonx.Encode(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestResponsesCustomToolDoneKeepsNonStringArguments(t *testing.T) {
	t.Parallel()
	for _, arguments := range []string{`5`, `true`, `{"a":1}`} {
		restorer := newResponsesRestorer(t)
		event := parseLoweringValue(t, `{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"c","name":"foo","arguments":`+arguments+`}}`).(*jsonx.Object)
		events, err := restorer.Push(event)
		if err != nil {
			t.Fatal(err)
		}
		if len(events) != 1 {
			t.Fatalf("%s: events = %d", arguments, len(events))
		}
		item := events[0].Field("item").(*jsonx.Object)
		if got := encodeLowering(t, item.Field("input")); got != arguments {
			t.Fatalf("%s: input = %s", arguments, got)
		}
	}
}

func TestResponsesCustomToolAddedNumberThenEmptyDone(t *testing.T) {
	t.Parallel()
	restorer := newResponsesRestorer(t)
	added := parseLoweringValue(t, `{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"c","name":"foo","arguments":5}}`).(*jsonx.Object)
	if _, err := restorer.Push(added); err != nil {
		t.Fatal(err)
	}
	done := parseLoweringValue(t, `{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"c","name":"foo","arguments":""}}`).(*jsonx.Object)
	events, err := restorer.Push(done)
	if err != nil {
		t.Fatal(err)
	}
	encoded := encodeLowering(t, events)
	if !strings.Contains(encoded, `"delta":5`) || !strings.Contains(encoded, `"input":5`) {
		t.Fatalf("events = %s", encoded)
	}
}

func TestResponsesCustomToolEmptyItemIDUsesIndex(t *testing.T) {
	t.Parallel()
	restorer := newResponsesRestorer(t)
	added := parseLoweringValue(t, `{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"c","name":"foo","arguments":"x"}}`).(*jsonx.Object)
	if _, err := restorer.Push(added); err != nil {
		t.Fatal(err)
	}
	delta := parseLoweringValue(t, `{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"","delta":"z"}`).(*jsonx.Object)
	events, err := restorer.Push(delta)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 0 {
		t.Fatalf("events = %s", encodeLowering(t, events))
	}
	done := parseLoweringValue(t, `{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"c","name":"foo","arguments":""}}`).(*jsonx.Object)
	events, err = restorer.Push(done)
	if err != nil {
		t.Fatal(err)
	}
	if got := encodeLowering(t, events); !strings.Contains(got, `"input":"xz"`) {
		t.Fatalf("events = %s", got)
	}
}

func TestResponsesCustomToolEmptyLengthArguments(t *testing.T) {
	t.Parallel()
	for _, arguments := range []string{`[]`, `{"length":0,"a":1}`} {
		restorer := newResponsesRestorer(t)
		event := parseLoweringValue(t, `{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"c","name":"foo","arguments":`+arguments+`}}`).(*jsonx.Object)
		events, err := restorer.Push(event)
		if err != nil {
			t.Fatal(err)
		}
		item := events[0].Field("item").(*jsonx.Object)
		if got := encodeLowering(t, item.Field("input")); got != `""` {
			t.Fatalf("%s: input = %s", arguments, got)
		}
	}
	restorer := newResponsesRestorer(t)
	added := parseLoweringValue(t, `{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"c","name":"foo","arguments":[]}}`).(*jsonx.Object)
	if _, err := restorer.Push(added); err != nil {
		t.Fatal(err)
	}
	done := parseLoweringValue(t, `{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"c","name":"foo","arguments":""}}`).(*jsonx.Object)
	events, err := restorer.Push(done)
	if err != nil {
		t.Fatal(err)
	}
	got := encodeLowering(t, events)
	if strings.Contains(got, `.delta`) || !strings.Contains(got, `"input":""`) {
		t.Fatalf("events = %s", got)
	}
}

func TestResponsesCustomToolNonStringItemIDDoesNotMatchByIndex(t *testing.T) {
	t.Parallel()
	for _, id := range []string{`null`, `5`} {
		restorer := newResponsesRestorer(t)
		added := parseLoweringValue(t, `{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"c","name":"foo","arguments":"{\"input\":\"x\"}"}}`).(*jsonx.Object)
		if _, err := restorer.Push(added); err != nil {
			t.Fatal(err)
		}
		delta := parseLoweringValue(t, `{"type":"response.function_call_arguments.delta","output_index":0,"item_id":`+id+`,"delta":"z"}`).(*jsonx.Object)
		events, err := restorer.Push(delta)
		if err != nil {
			t.Fatal(err)
		}
		if len(events) != 1 || encodeLowering(t, events[0].Field("item_id")) != id {
			t.Fatalf("%s: events = %s", id, encodeLowering(t, events))
		}
	}
}

func TestChatCustomToolArrayErrors(t *testing.T) {
	for input, want := range map[string]string{`{}`: "Cannot read properties of undefined (reading 'some')", `{"messages":[],"tools":{}}`: "payload.tools?.some is not a function", `{"messages":[{"role":"assistant","tool_calls":{}}]}`: "message.tool_calls?.some is not a function"} {
		if _, err := lowering.LowerChatCustomTools(parseJSON(t, input)); err == nil || err.Error() != want {
			t.Errorf("%s: %v", input, err)
		}
	}
}

func TestResponsesCustomToolScope(t *testing.T) {
	if plan, err := lowering.LowerResponsesCustomTools(parseJSON(t, `{"input":[],"tool_choice":{"type":"allowed_tools","tools":[null]}}`)); err != nil || plan != nil {
		t.Fatal(plan, err)
	}
	plan, err := lowering.LowerResponsesCustomTools(parseJSON(t, `{"input":[{"type":"function_call","name":"f","namespace":null,"call_id":"a","arguments":"{}"}],"tools":[{"type":"custom","name":"f"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	tools, _ := plan.Payload.Array("tools")
	if tools.At(0).(*jsonx.Object).Field("name") != "f_2" {
		t.Fatal(encodeLowering(t, plan.Payload))
	}
	plan, err = lowering.LowerResponsesCustomTools(parseJSON(t, `{"input":[],"tools":[{"type":"namespace","name":"ns","tools":[{"type":"custom","name":"f"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	restore := plan.NewStreamRestorer(func() string { return "new" }, logger)
	events, err := restore.Push(parseJSON(t, `{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","name":"ns.f","namespace":null,"arguments":"","id":"fc_1"}}`))
	if err != nil || len(events) == 0 {
		t.Fatal(events, err)
	}
	item, _ := events[len(events)-1].Object("item")
	if item.Field("id") != "ctc_1" || item.Field("namespace") != "ns" || item.Field("name") != "f" {
		t.Fatal(encodeLowering(t, events))
	}
	event := parseJSON(t, `{"type":"response.function_call_arguments.done","output_index":1,"name":"f","namespace":"ns","arguments":"","item_id":"fc_2"}`)
	events, err = restore.Push(event)
	if err != nil || len(events) != 1 || events[0] != event {
		t.Fatal(events, err)
	}
	_, err = restore.Push(parseJSON(t, `{"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","name":"ns.f","id":null}}`))
	if err == nil || err.Error() != "Cannot read properties of null (reading 'startsWith')" {
		t.Fatal(err)
	}
}

func TestStandaloneToolTextMutation(t *testing.T) {
	item := parseJSON(t, `{"name":"f","output":[{"type":"input_image","image_url":"x"},{"type":"input_text","text":"t"}]}`)
	for i := 1; i <= 2; i++ {
		parts, err := lowering.LowerResponsesStandaloneToolOutputContent(item, 0)
		if err != nil {
			t.Fatal(err)
		}
		if text := parts.At(parts.Len() - 1).(*jsonx.Object).Field("text"); text != "t"+strings.Repeat("</external_f>", i) {
			t.Fatal(text)
		}
	}
}

func checkRestoredEvent(t *testing.T, restore lowering.StreamRestorer, event, want string) {
	t.Helper()
	events, err := restore.Push(parseJSON(t, event))
	if err != nil {
		t.Fatal(err)
	}
	if got := encodeLowering(t, events); got != "["+want+"]" {
		t.Errorf("got %s, want [%s]", got, want)
	}
}

func TestResponsesHistoricalCustomCollision(t *testing.T) {
	const function = `{"type":"function_call","call_id":"c1","name":"x","namespace":null,"arguments":"{}"}`
	const custom = `{"type":"custom_tool_call","call_id":"c2","name":"x","input":"v"}`
	const lowered = `{"call_id":"c2","type":"function_call","name":"x_2","arguments":"{\"input\":\"v\"}"}`
	for _, tc := range []struct{ name, history, want string }{
		{"function first", function + "," + custom, function + "," + lowered},
		{"custom first", custom + "," + function, lowered + "," + function},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := lowering.LowerResponsesCustomTools(parseJSON(t, `{"input":[`+tc.history+`],"tool_choice":{"type":"custom","name":"x"}}`))
			if err != nil {
				t.Fatal(err)
			}
			if got := encodeLowering(t, plan.Payload); got != `{"input":[`+tc.want+`],"tool_choice":{"type":"function","name":"x_2"}}` {
				t.Error(got)
			}

			restore := plan.NewStreamRestorer(func() string { return "new" }, logger)
			const plain = `{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","name":"x"}}`
			checkRestoredEvent(t, restore, plain, plain)
			checkRestoredEvent(t, restore,
				`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"fc_2","name":"x_2"}}`,
				`{"type":"response.output_item.added","output_index":1,"item":{"type":"custom_tool_call","id":"ctc_2","name":"x","input":""}}`)
		})
	}
}

func TestResponsesHistoricalFunctionShadowsQualifiedCustom(t *testing.T) {
	plan, err := lowering.LowerResponsesCustomTools(parseJSON(t, `{"tools":[{"type":"namespace","name":"a","tools":[{"type":"custom","name":"x"}]}],"input":[{"type":"function_call","name":"a.x","namespace":null}]}`))
	if err != nil {
		t.Fatal(err)
	}
	restore := plan.NewStreamRestorer(func() string { return "new" }, logger)
	for _, event := range []string{
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_2","name":"a.x"}}`,
		`{"type":"response.completed","response":{"output":[],"tool_choice":{"type":"function","name":"a.x"}}}`,
	} {
		checkRestoredEvent(t, restore, event, event)
	}
}

func TestResponsesHistoricalNullNamespaceSelector(t *testing.T) {
	for _, tc := range []struct{ name, extraTool, wire string }{
		{"history only", "", "x"},
		{"declared custom", `,{"type":"custom","name":"x"}`, "x_2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := lowering.LowerResponsesCustomTools(parseJSON(t, `{"tools":[{"type":"function","name":"x"}`+tc.extraTool+`],"input":[{"type":"custom_tool_call","name":"x","namespace":null,"input":"v"}],"tool_choice":{"type":"custom","name":"x"}}`))
			if err != nil {
				t.Fatal(err)
			}
			input, _ := plan.Payload.Array("input")
			if got := encodeLowering(t, input); got != `[{"namespace":null,"type":"function_call","name":"`+tc.wire+`","arguments":"{\"input\":\"v\"}"}]` {
				t.Error(got)
			}
			if got := encodeLowering(t, plan.Payload.Field("tool_choice")); got != `{"type":"function","name":"`+tc.wire+`"}` {
				t.Error(got)
			}
			tools, _ := plan.Payload.Array("tools")
			if tc.extraTool != "" && tools.At(1).(*jsonx.Object).Field("name") != tc.wire {
				t.Error(encodeLowering(t, tools))
			}
		})
	}
}

func TestResponsesStreamFieldTypes(t *testing.T) {
	for _, tc := range []struct {
		id, ns  string
		invalid bool
	}{{"7", "null", true}, {`"fc_a"`, "7", false}} {
		events, err := newResponsesRestorer(t).Push(parseJSON(t, `{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","name":"foo","namespace":`+tc.ns+`,"id":`+tc.id+`}}`))
		if tc.invalid {
			if err == nil || err.Error() != "id.startsWith is not a function" {
				t.Fatal(err)
			}
			continue
		}
		if err != nil || len(events) != 1 {
			t.Fatal(events, err)
		}
		item, _ := events[0].Object("item")
		if item.Field("type") != "custom_tool_call" || item.Field("id") != "ctc_a" {
			t.Fatal(encodeLowering(t, events))
		}
	}
	plan, err := lowering.LowerResponsesCustomTools(parseJSON(t, `{"tools":[{"type":"custom","name":7}]}`))
	if err != nil {
		t.Fatal(err)
	}
	event := parseJSON(t, `{"type":"response.function_call_arguments.done","output_index":0,"item_id":"fc_a","name":7,"arguments":""}`)
	events, err := plan.NewStreamRestorer(func() string { return "new" }, logger).Push(event)
	if err != nil || len(events) != 1 || events[0] != event {
		t.Fatal(events, err)
	}
}

func TestChatCustomToolIteration(t *testing.T) {
	const invalid = "object is not iterable (cannot read property Symbol(Symbol.iterator))"
	const tools = `{"tools":[{"type":"custom","custom":{"name":"x"}}],`
	for fields, want := range map[string]string{`"functions":{},"messages":[]`: invalid, `"messages":[{"role":"assistant","tool_calls":{}}]`: invalid, `"messages":null`: "payload.messages is not iterable"} {
		if _, err := lowering.LowerChatCustomTools(parseJSON(t, tools+fields+"}")); err == nil || err.Error() != want {
			t.Errorf("%s: %v", fields, err)
		}
	}
	plan, err := lowering.LowerChatCustomTools(parseJSON(t, tools+`"messages":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	r := plan.NewStreamRestorer(logger)
	events, err := r.Push(parseJSON(t, `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"__proto__":5,"type":"function","function":{"name":"x","arguments":"a"}}]}}]}`))
	if err != nil || len(events) != 1 || strings.Contains(encodeLowering(t, events), "__proto__") {
		t.Fatal(events, err)
	}
	_, err = r.Push(parseJSON(t, `{"choices":[{"index":0,"finish_reason":"stop","delta":{"tool_calls":{}}}]}`))
	if err == nil || err.Error() != "openingNonTerminal is not iterable" {
		t.Fatal(err)
	}
}
