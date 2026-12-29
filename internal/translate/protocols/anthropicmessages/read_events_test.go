package anthropicmessages

import (
	"log/slog"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
)

type capturedTurn struct {
	refs           *roundtrip.ReferenceBuilder
	content, state *jsonx.Array
}

func (c *capturedTurn) Builder() *roundtrip.ReferenceBuilder { return c.refs }

func (c *capturedTurn) OnAssistantTurn(_ int, turn, state jsonx.Value) {
	c.content, _ = turn.(*jsonx.Object).Array("content")
	c.state, _ = state.(*jsonx.Object).Array("content")
}

type blockResult struct {
	*capturedTurn
	output  *ir.Collector
	records []ir.Record
	pulls   int
	err     error
}

func readOneBlock(t *testing.T, ctx readContext, index int, block string, delta *jsonx.Object) blockResult {
	t.Helper()
	events := []*jsonx.Object{parsedObject(t, `{"type":"message_start","message":{"id":"id","model":"m","content":[],"usage":{}}}`), blockStart(index, parsedObject(t, block))}
	if delta != nil {
		events = append(events, jsonx.NewObject(jsonx.M("type", "content_block_delta"), jsonx.M("index", jsonx.Int(int64(index))), jsonx.M("delta", delta)))
	}
	events = append(events, blockStop(index), parsedObject(t, `{"type":"message_stop"}`))
	result := blockResult{capturedTurn: &capturedTurn{refs: roundtrip.NewReferenceBuilder()}, output: ir.NewCollector()}
	frames := func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
		for _, event := range events {
			result.pulls++
			if !yield(common.EventFrame(event), nil) {
				return
			}
		}
	}
	ctx.logger = slog.New(slog.DiscardHandler)
	for record, err := range readEvents(frames, ctx, result.capturedTurn) {
		if err != nil {
			result.err = err
			break
		}
		if _, err := result.output.Apply(record); err != nil {
			t.Fatal(err)
		}
		result.records = append(result.records, record)
	}
	return result
}

const toolBlock = `{"type":"tool_use","id":"id","name":"f","input":{}}`

func TestReadCustomToolStop(t *testing.T) {
	t.Parallel()
	for _, arg := range []string{"[]", `"s"`, "null"} {
		t.Run(arg, func(t *testing.T) {
			t.Parallel()
			ctx := readContext{names: composition.ToolNames{Custom: map[string]bool{"f": true}}}
			got := readOneBlock(t, ctx, 0, toolBlock, jsonx.NewObject(jsonx.M("type", "input_json_delta"), jsonx.M("partial_json", arg)))
			checkError(t, got.err, "TypeError", "Expected a JSON object")
			if got.pulls != 4 || got.output.Value(ir.ItemPath(0, 0).Join("input")) != "" || !got.output.IsOpen(ir.ItemPath(0, 0)) {
				t.Fatalf("pulled %d frames, records %v", got.pulls, got.records)
			}
		})
	}
}

func TestReadInvalidBlockFields(t *testing.T) {
	t.Parallel()
	const text = `{"type":"text","text":""}`
	const thinking = `{"type":"thinking","thinking":""}`
	const undef = "output IR writes cannot carry undefined"
	const nonString = "output IR append requires a string value"
	const nullType = "Cannot read properties of null (reading 'type')"
	for _, tc := range []struct{ block, delta, message string }{
		{`{"type":"text"}`, "", undef},
		{`{"type":"text","text":null}`, "", nonString},
		{`{"type":"thinking"}`, "", undef},
		{`{"type":"thinking","thinking":3}`, "", nonString},
		{text, `{"type":"text_delta"}`, undef},
		{text, `{"type":"text_delta","text":2}`, nonString},
		{thinking, `{"type":"thinking_delta"}`, undef},
		{thinking, `{"type":"thinking_delta","thinking":null}`, nonString},
		{toolBlock, `{"type":"input_json_delta"}`, undef},
		{toolBlock, `{"type":"input_json_delta","partial_json":null}`, nonString},
		{`{"type":"text","text":"","citations":[null]}`, "", nullType},
		{`{"type":"text","text":"","citations":{}}`, "", "value is not iterable"},
		{`{"type":"text","text":"","citations":1}`, "", "value is not iterable"},
		{`{"type":"text","text":"","citations":[{"type":"web_search_result_location"}]}`, "", `output IR values cannot contain undefined: ["choices",0,"items",0,"content",0,"annotations",0,"source"]`},
		{`{"type":"text","text":"","citations":"bad"}`, "", "block.citations.flatMap is not a function"},
		{text, `{"type":"citations_delta","citation":null}`, nullType},
		{text, `{"type":"citations_delta"}`, "Cannot read properties of undefined (reading 'type')"},
		{`{"type":"fallback"}`, "", "Cannot read properties of undefined (reading 'model')"},
		{`{"type":"fallback","to":null}`, "", "Cannot read properties of null (reading 'model')"},
	} {
		t.Run(tc.block+tc.delta, func(t *testing.T) {
			t.Parallel()
			var delta *jsonx.Object
			pulls := 2
			if tc.delta != "" {
				delta = parsedObject(t, tc.delta)
				pulls++
			}
			got := readOneBlock(t, readContext{}, 0, tc.block, delta)
			checkError(t, got.err, "TypeError", tc.message)
			fragments := 0
			if tc.message == undef || tc.message == nonString {
				fragments = 1
			}
			if got.pulls != pulls || len(got.refs.Fragments()) != fragments || (delta == nil && got.output.Value(ir.ItemPath(0, 0)) != jsonx.Undefined) {
				t.Fatalf("pulled %d frames, records %v", got.pulls, got.records)
			}
		})
	}
}

func TestReadWrappedNull(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"input", "arguments"} {
		t.Run(field, func(t *testing.T) {
			t.Parallel()
			ctx := readContext{names: composition.ToolNames{Custom: map[string]bool{"f": field == "input"}}, enveloped: composition.NameSet{"f": field == "arguments"}}
			got := readOneBlock(t, ctx, 0, toolBlock, parsedObject(t, `{"type":"input_json_delta","partial_json":null}`))
			if got.err != nil || got.output.Value(ir.ItemPath(0, 0).Join(field)) != "null" {
				t.Fatalf("records %v, err %v", got.records, got.err)
			}
		})
	}
}

func TestReadCitationSources(t *testing.T) {
	t.Parallel()
	got := readOneBlock(t, readContext{}, 0, `{"type":"text","text":"","citations":[{"type":"search_result_location","source":null},{"type":"search_result_location","source":null,"cited_text":"x"}]}`, parsedObject(t, `{"type":"citations_delta","citation":{"type":"web_search_result_location","url":null}}`))
	if got.err != nil {
		t.Fatal(got.err)
	}
	annotations := got.output.Value(ir.ItemPath(0, 0).Join("content", 0, "annotations"))
	if text := common.JSONText(annotations); text != `[{"type":"source_citation","source_kind":"search_result","source":null},{"type":"source_citation","source_kind":"search_result","source":null,"source_text":"x"},{"type":"source_citation","source_kind":"url","source":null}]` {
		t.Fatal(text)
	}
}

func TestReadOpaqueIndex(t *testing.T) {
	t.Parallel()
	got := readOneBlock(t, readContext{}, 4294967295, `{"type":"redacted_thinking","data":"x"}`, nil)
	if got.err != nil || got.state == nil || got.content == nil || got.content.Len() != 0 || got.state.Len() != 0 {
		t.Fatalf("turn %v, state %v, err %v", got.content, got.state, got.err)
	}
}

func TestReadLargeIndexFields(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"text", "thinking"} {
		for _, value := range []string{"", "x"} {
			got := readOneBlock(t, readContext{}, 4294967295, `{"type":"`+field+`","`+field+`":"`+value+`"}`, nil)
			if got.err != nil || got.content == nil || got.state == nil || got.content.Len() != 0 || got.state.Len() != len(value) {
				t.Fatalf("%s %q: turn %v, state %v, err %v", field, value, got.content, got.state, got.err)
			}
		}
	}
}

func TestReadInvalidAppendFragments(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		block string
		delta *jsonx.Object
		count int
	}{
		{`{"type":"text","text":1}`, nil, 1},
		{`{"type":"text","text":"x"}`, parsedObject(t, `{"type":"text_delta","text":1}`), 2},
	} {
		got := readOneBlock(t, readContext{}, 0, tc.block, tc.delta)
		checkError(t, got.err, "TypeError", "output IR append requires a string value")
		if fragments := got.refs.Fragments(); len(fragments) != tc.count || fragments[tc.count-1] != jsonx.Int(1) {
			t.Fatalf("fragments %v", got.refs.Fragments())
		}
	}
}

func TestReadPrimitiveMessageDelta(t *testing.T) {
	t.Parallel()
	for _, delta := range []any{jsonx.Int(1), "abc", false} {
		frames := func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
			if !yield(common.EventFrame(parsedObject(t, `{"type":"message_start","message":{"id":"id","model":"m"}}`)), nil) {
				return
			}
			if yield(common.EventFrame(jsonx.NewObject(jsonx.M("type", "message_delta"), jsonx.M("delta", delta))), nil) {
				t.Fatal("pulled after invalid delta")
			}
		}
		var failure error
		for _, err := range readEvents(frames, readContext{}, &capturedTurn{}) {
			failure = err
		}
		checkError(t, failure, "TypeError", "Cannot use 'in' operator to search for 'stop_details' in "+common.StringOf(delta))
	}
}

func TestReadTextConversionError(t *testing.T) {
	t.Parallel()
	got := readOneBlock(t, readContext{}, 0, `{"type":"text","text":{"toString":"x"}}`, nil)
	checkError(t, got.err, "TypeError", "Cannot convert object to primitive value")
}
