package jsvalue_test

import (
	"errors"
	"iter"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaicompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
)

func object(t *testing.T, text string) *jsonx.Object {
	t.Helper()
	value, err := jsonx.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return value.(*jsonx.Object)
}

func events(t *testing.T, texts []string) iter.Seq2[*jsonx.Object, error] {
	return func(yield func(*jsonx.Object, error) bool) {
		for _, text := range texts {
			if !yield(object(t, text), nil) {
				return
			}
		}
	}
}

// Raw numbers cannot be concatenated, but are kept where they are only assigned.
func TestRawNumbersInStreams(t *testing.T) {
	t.Parallel()
	anthropic := func(block string, deltas ...string) []string {
		out := []string{
			`{"type":"message_start","message":{"id":"m","model":"x"}}`,
			`{"type":"content_block_start","index":0,"content_block":` + block + `}`,
		}
		for _, delta := range deltas {
			out = append(out, `{"type":"content_block_delta","index":0,"delta":`+delta+`}`)
		}
		return out
	}
	chat := func(deltas ...string) (out []string) {
		for _, delta := range deltas {
			out = append(out, `{"choices":[{"index":0,"delta":`+delta+`}]}`)
		}
		return out
	}
	anthropicBlock := func(result *jsonx.Object) jsonx.Value {
		content, _ := result.Array("content")
		return content.At(0)
	}
	chatMessage := func(result *jsonx.Object) jsonx.Value {
		choices, _ := result.Array("choices")
		return choices.At(0).(*jsonx.Object).Field("message")
	}
	const nothing = `"role":"assistant","content":null,"refusal":null`

	for _, group := range []struct {
		name       string
		reassemble func(iter.Seq2[*jsonx.Object, error]) (*jsonx.Object, error)
		part       func(*jsonx.Object) jsonx.Value
		cases      []struct {
			events []string
			want   string // of the part; empty for a TypeError
		}
	}{
		{"anthropic", anthropicmessages.Reassemble, anthropicBlock, []struct {
			events []string
			want   string
		}{
			{anthropic(`{"type":"text","text":""}`, `{"type":"text_delta","text":1.0}`), ""},
			{anthropic(`{"type":"text","text":""}`, `{"type":"text_delta","text":["a",[1.0]]}`), ""},
			{anthropic(`{"type":"text","text":1.0}`, `{"type":"text_delta","text":"a"}`), ""},
			{anthropic(`{"type":"thinking","thinking":""}`, `{"type":"thinking_delta","thinking":1.0}`), ""},
			{anthropic(`{"type":"tool_use","input":{}}`, `{"type":"input_json_delta","partial_json":1.0}`), ""},
			{anthropic(`{"type":"thinking","thinking":""}`, `{"type":"signature_delta","signature":1.0}`), `{"type":"thinking","thinking":"","signature":1.0}`},
		}},
		{"chat", openaichatcompletions.Reassemble, chatMessage, []struct {
			events []string
			want   string
		}{
			{chat(`{"tool_calls":[{"index":0,"function":{"arguments":1.0}}]}`), ""},
			{chat(`{"tool_calls":[{"index":0,"function":{"arguments":"a"}}]}`, `{"tool_calls":[{"index":0,"function":{"arguments":1.0}}]}`), ""},
			{chat(`{"tool_calls":[{"index":0,"type":"custom","custom":{"input":1.0}}]}`), ""},
			{chat(`{"function_call":{"arguments":1.0}}`), ""},
			{chat(`{"audio":{"data":1.0}}`), ""},
			{chat(`{"audio":{"transcript":1.0}}`), ""},
			{
				chat(`{"tool_calls":[{"index":0,"id":"i","function":{"name":1.0,"arguments":"{}"}}]}`),
				`{` + nothing + `,"tool_calls":[{"id":"i","type":"function","function":{"name":1.0,"arguments":"{}"}}]}`,
			},
			{chat(`{"content":1.0,"refusal":1.0}`), `{` + nothing + `}`},
			// reasoning_content became a known string-only field in upstream #1043.
			{chat(`{"reasoning_content":1.0}`), `{` + nothing + `}`},
			{chat(`{"reasoning_content":1.0}`, `{"reasoning_content":1.0}`), `{` + nothing + `}`},
			// Unknown extension fields must still preserve exact raw numbers.
			{chat(`{"future_reasoning_extension":1.0}`), `{` + nothing + `,"future_reasoning_extension":1.0}`},
			{chat(`{"future_reasoning_extension":1.0}`, `{"future_reasoning_extension":1.0}`), `{` + nothing + `,"future_reasoning_extension":1.0}`},
		}},
		{"completions", openaicompletions.Reassemble, nil, []struct {
			events []string
			want   string
		}{
			{[]string{`{"choices":[{"index":0,"text":1.0}]}`}, ""},
			{[]string{`{"choices":[{"index":0,"text":"a"}]}`, `{"choices":[{"index":0,"text":1.0}]}`}, ""},
		}},
	} {
		t.Run(group.name, func(t *testing.T) {
			t.Parallel()
			for _, test := range group.cases {
				result, err := group.reassemble(events(t, test.events))
				if test.want == "" {
					checkConversionError(t, test.events[len(test.events)-1], err)
				} else if err != nil {
					t.Errorf("%s: %v", test.events, err)
				} else if got := common.JSONText(group.part(result)); got != test.want {
					t.Errorf("%s: got %s, want %s", test.events, got, test.want)
				}
			}
		})
	}
}

func checkConversionError(t *testing.T, input string, err error) {
	t.Helper()
	var typeError *jsonx.TypeError
	if !errors.As(err, &typeError) || err.Error() != "Cannot convert object to primitive value" {
		t.Errorf("%s: got error %v", input, err)
	}
}

func TestRawNumberAfterFailure(t *testing.T) {
	t.Parallel()
	accumulator := anthropicmessages.NewEventAccumulator()
	for _, step := range []struct {
		event string
		fails bool
	}{
		{`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"a"}}`, false},
		{`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":1.0}}`, true},
		{`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"b"}}`, false},
	} {
		err := accumulator.Accept(object(t, step.event))
		if step.fails {
			checkConversionError(t, step.event, err)
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if block, _ := accumulator.ContentBlock(0); common.JSONText(block) != `{"type":"text","text":"ab","citations":null}` {
		t.Errorf("got %s", common.JSONText(block))
	}
}

func TestRawNumbersInResponses(t *testing.T) {
	t.Parallel()
	payload := `{"tools":[{"type":"namespace","name":1.0,"description":"","tools":[]}]}`
	request := object(t, payload)
	_, err := openairesponses.FillEmptyNamespaceDescriptions(request)
	if err == nil || err.Error() != "Cannot read properties of undefined (reading 'map')" {
		t.Fatalf("missing input must fail before namespace conversion: %v", err)
	}
	request.Set("input", jsonx.NewArray())
	_, err = openairesponses.FillEmptyNamespaceDescriptions(request)
	checkConversionError(t, common.JSONText(request), err)

	event := object(t, `{"type":"error","message":1.0,"error":{"message":"x"}}`)
	accumulator := openairesponses.NewEventAccumulator()
	if err := accumulator.Accept(event); err != nil {
		t.Fatal(err)
	}
	if _, failure, err := accumulator.Outcome(); failure != event || err != nil {
		t.Errorf("got outcome %v, %v", failure, err)
	}
	_, err = accumulator.Result()
	checkConversionError(t, common.JSONText(event), err)
}

func TestRawNumbersInImageForm(t *testing.T) {
	t.Parallel()
	body := openaiimages.EditsBody(&openaiimages.EditsRequest{Parameters: object(t, `{"n":1.0}`)}, "m")
	if body.Kind != common.BodyMultipart || body.Parts[0].Value != "1.0" {
		t.Errorf("got %v", body)
	}
}

func TestOwnPropertiesOfRawNumber(t *testing.T) {
	t.Parallel()
	raw, err := jsonx.Parse("1.0")
	if err != nil {
		t.Fatal(err)
	}
	members, ok := jsvalue.OwnProperties(raw)
	if !ok || common.JSONText(members) != `{"rawJSON":"1.0"}` {
		t.Errorf("got %v, %v", common.JSONText(members), ok)
	}
	normal, err := jsonx.Parse("1")
	if err != nil {
		t.Fatal(err)
	}
	members, ok = jsvalue.OwnProperties(normal)
	if !ok || members.Len() != 0 {
		t.Errorf("got %v, %v", common.JSONText(members), ok)
	}
}
