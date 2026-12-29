package openaichatcompletions

import (
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	tt "github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

func choiceFrames(t *testing.T, choices string) composition.Frames {
	t.Helper()
	entries := array(parseValue(t, choices))
	return func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
		for _, entry := range entries.All() {
			chunk := jsonx.NewObject(jsonx.M("model", "m"), jsonx.M("choices", jsonx.NewArray(entry)))
			if !yield(common.EventFrame(chunk), nil) {
				return
			}
		}
	}
}

func TestReasoningAtLengthLimit(t *testing.T) {
	t.Parallel()
	frames := choiceFrames(t, `[
		{"index":0,"delta":{"reasoning":"first"}},
		{"index":0,"delta":{"content":"x"}},
		{"index":0,"delta":{"reasoning":"a"},"finish_reason":"length"}
	]`)
	var statuses []ir.Status
	for record, err := range ReadEvents(frames, newTrace(), ReadOptions{}) {
		if err != nil {
			t.Fatal(err)
		}
		if end, ok := record.(ir.ItemEnd); ok {
			statuses = append(statuses, end.Status)
		}
	}
	if !slices.Equal(statuses, []ir.Status{ir.Completed, ir.Completed, ir.Incomplete}) {
		t.Fatalf("item statuses %v", statuses)
	}
}

func TestMissingCitationURL(t *testing.T) {
	t.Parallel()
	frames := choiceFrames(t, `[{"index":0,"delta":{"content":"a","annotations":[
		{"type":"url_citation","url_citation":{"start_index":0,"end_index":1}}
	]}}]`)
	for record, err := range ReadEvents(frames, newTrace(), ReadOptions{}) {
		if record != nil {
			t.Fatalf("unexpected record from rejected frame: %v", record)
		}
		checkError(t, err, "TypeError", `output IR values cannot contain undefined: ["choices",0,"items",0,"content",0,"annotations",0,"source"]`)
		return
	}
	t.Fatal("expected citation error")
}

func TestToolFieldSwitch(t *testing.T) {
	t.Parallel()
	frames := choiceFrames(t, `[
		{"index":0,"delta":{"tool_calls":[{"index":0,"type":"custom","id":"c","custom":{"name":"f","input":"a"}}]}},
		{"index":0,"delta":{"tool_calls":[{"index":0,"type":"function","function":{"arguments":"b"}}]},"finish_reason":"tool_calls"}
	]`)
	trace := newTrace()
	var inputs []string
	for record, err := range ReadEvents(frames, trace, ReadOptions{}) {
		if err != nil {
			t.Fatal(err)
		}
		if w, ok := record.(ir.Write); ok && w.Kind == ir.Append && w.Path[4] == "input" {
			inputs = append(inputs, w.Value.(string))
		}
	}
	if !slices.Equal(inputs, []string{"a", "b"}) {
		t.Fatalf("custom item inputs %q", inputs)
	}
	state := ir.ValueAt(trace.calls, ir.Path{0, "fieldState", "tool_calls", 0, "function", "arguments"})
	field, ok := state.(tt.ReadField)
	if !ok || field.Text != "b" || !slices.Equal(field.FragmentIDs, []int{1}) {
		t.Fatalf("function field = %#v", state)
	}
}

func TestToolNonStringFragment(t *testing.T) {
	t.Parallel()
	frames := choiceFrames(t, `[
		{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"f","arguments":"x"}}]}},
		{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":5}}]},"finish_reason":"stop"}
	]`)
	var got error
	for record, err := range ReadEvents(frames, newTrace(), ReadOptions{}) {
		if err != nil {
			got = err
			break
		}
		_ = record
	}
	checkError(t, got, "TypeError", "output IR append requires a string value")
}

func TestEnvelopedToolNonStringFragment(t *testing.T) {
	t.Parallel()
	enveloped := composition.NameSet{}
	enveloped.Add("f")
	frames := choiceFrames(t, `[
		{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"f","arguments":""}}]}},
		{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":5}}]},"finish_reason":"stop"}
	]`)
	collector, records := ir.Consume(ReadEvents(frames, newTrace(), ReadOptions{EnvelopedFunctionToolNames: enveloped}))
	count := 0
	for record, err := range records {
		if err != nil {
			t.Fatal(err)
		}
		_ = record
		count++
	}
	if count != 8 {
		t.Fatalf("got %d IR records", count)
	}
	checkValue(t, collector.Value(ir.Path{"choices", 0, "items", 0, "arguments"}), `"5"`)
}

func TestChoiceWireValues(t *testing.T) {
	t.Parallel()
	frames := choiceFrames(t, `[{"index":0,"delta":{"tool_calls":[null]},"finish_reason":"stop"}]`)
	var frameErr error
	for record, err := range ReadEvents(frames, newTrace(), ReadOptions{}) {
		if record != nil {
			t.Fatalf("unexpected record %v", record)
		}
		frameErr = err
	}
	checkError(t, frameErr, "TypeError", "Cannot read properties of null (reading 'custom')")
	frames = choiceFrames(t, `[{"index":0,"delta":{"content":"x"},"finish_reason":"stop","logprobs":{"content":"abcd"}}]`)
	collector, records := ir.Consume(ReadEvents(frames, newTrace(), ReadOptions{}))
	count := 0
	for _, err := range records {
		if err != nil {
			t.Fatal(err)
		}
		count++
	}
	if count != 16 {
		t.Fatalf("got %d IR records", count)
	}
	checkValue(t, collector.Value(ir.Path{"choices", 0, "logprobs", 0, "tokens"}), `["a","b","c","d"]`)
}

func TestCustomToolNullFragment(t *testing.T) {
	frames := choiceFrames(t, `[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c","type":"custom","custom":{"name":"f","input":"x"}}]}},{"index":0,"delta":{"tool_calls":[{"index":0,"custom":{"input":null}}]},"finish_reason":"stop"}]`)
	count := 0
	for _, err := range ReadEvents(frames, newTrace(), ReadOptions{}) {
		if err != nil {
			checkError(t, err, "TypeError", "output IR append requires a string value")
			if count != 5 {
				t.Fatal(count)
			}
			return
		}
		count++
	}
	t.Fatal("expected append error")
}

func TestDigestToolCallLists(t *testing.T) {
	_, err := digestMaterial(parseValue(t, `{"tool_calls":null}`), 1)
	checkError(t, err, "TypeError", "Cannot read properties of null (reading 'map')")
	if _, err := digestMaterial(parseValue(t, `{"tool_calls":{"length":-1}}`), 4); err != nil {
		t.Fatal(err)
	}
}
