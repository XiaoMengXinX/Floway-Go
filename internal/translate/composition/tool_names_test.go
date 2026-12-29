package composition_test

import (
	"errors"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
)

func TestAllocateToolNamesPreservesWireValues(t *testing.T) {
	t.Parallel()
	for _, name := range []jsonx.Value{
		jsonx.Undefined, nil, false, jsonx.Int(1), jsonx.NewObject(),
		jsonx.NewArray(), jsonx.NewArray(nil), parse(`{"toString":1}`),
	} {
		tool := jsonx.NewObject(jsonx.M("type", "function"), jsonx.M("name", name))
		call := jsonx.NewObject(jsonx.M("type", "function_call"), jsonx.M("name", name))
		request := ir.Header{
			Tools:      []*jsonx.Object{parse(`{"type":"function","name":""}`), tool},
			ToolChoice: tool,
		}
		turns := []ir.Turn{{Kind: ir.AssistantTurn, Items: []*jsonx.Object{call}}}
		header, renamed, names, err := composition.AllocateToolNames(request, turns)
		if err != nil {
			t.Fatalf("name %v: %v", name, err)
		}
		if header.Tools[1].Field("name") != name || header.ToolChoice.(*jsonx.Object).Field("name") != name ||
			renamed[0].Items[0].Field("name") != name || len(names.Original) != 0 {
			t.Errorf("name %v: got %s, %s, %s, originals %v", name, encode(header.Tools[1]),
				encode(header.ToolChoice), encode(renamed[0].Items[0]), names.Original)
		}
	}
}

func TestUndeclaredToolSelectors(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		`{"type":"function"}`,
		`{"type":"custom"}`,
		`{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":null}]}`,
	} {
		request := ir.Header{Tools: []*jsonx.Object{parse(`{"type":"function","name":"f"}`)}, ToolChoice: parse(text)}
		header, _, _, err := composition.AllocateToolNames(request, nil)
		if err != nil || encode(header.ToolChoice) != text {
			t.Errorf("choice %s: got %s, %v", text, encode(header.ToolChoice), err)
		}
	}
}

func TestEnvelopeNullParameters(t *testing.T) {
	t.Parallel()
	request := ir.Header{Tools: []*jsonx.Object{
		parse(`{"type":"function","name":"a"}`),
		parse(`{"type":"function","name":"b","parameters":null}`),
	}}
	_, _, _, err := composition.EnvelopeRootToolSchemas(request, nil)
	if _, ok := errors.AsType[*jsonx.TypeError](err); !ok || err.Error() != "Cannot read properties of null (reading 'oneOf')" {
		t.Fatalf("unexpected schema error: %v", err)
	}
}

func TestNamespaceWireValues(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ namespace, want string }{
		{"null", ""}, {"[]", "_f"}, {"[null]", "_f"}, {`["a","b"]`, "a_b_f"},
		{"false", ""}, {"0", ""}, {`{"toString":1}`, ""},
	} {
		tool := parse(`{"type":"function","name":"f","namespace":` + tc.namespace + `}`)
		h, _, names, err := composition.AllocateToolNames(ir.Header{Tools: []*jsonx.Object{tool}, ToolChoice: tool}, nil)
		if tc.want == "" {
			want := "namespace.slice is not a function"
			if tc.namespace == "null" {
				want = "Cannot read properties of null (reading 'slice')"
			}
			if _, ok := errors.AsType[*jsonx.TypeError](err); !ok || err.Error() != want {
				t.Errorf("namespace %s: got %v", tc.namespace, err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Tools[0].Field("name") != tc.want || h.ToolChoice.(*jsonx.Object).Field("name") != tc.want || names.Original[tc.want].Namespace != tool.Field("namespace") {
			t.Errorf("namespace %s: tool %s, choice %s, originals %v", tc.namespace, encode(h.Tools[0]), encode(h.ToolChoice), names.Original)
		}
	}
}

func TestEnvelopeHistoricalArgumentsTypes(t *testing.T) {
	t.Parallel()
	tool := parse(`{"type":"function","name":"f","parameters":{"oneOf":[{}]}}`)
	for _, tc := range []struct {
		name string
		call *jsonx.Object
		want string
	}{
		{"null", parse(`{"type":"function_call","name":"f","arguments":null}`), `{"arguments":{"raw_arguments":null}}`},
		{"number", parse(`{"type":"function_call","name":"f","arguments":5}`), `{"arguments":{"raw_arguments":5}}`},
		{"missing", parse(`{"type":"function_call","name":"f"}`), `{"arguments":{}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			turns := []ir.Turn{{Kind: ir.AssistantTurn, Items: []*jsonx.Object{tc.call}}}
			_, result, _, err := composition.EnvelopeRootToolSchemas(ir.Header{Tools: []*jsonx.Object{tool}}, turns)
			if err != nil {
				t.Fatal(err)
			}
			got, ok := result[0].Items[0].Field("arguments").(string)
			if !ok || got != tc.want {
				t.Fatalf("got %v, want %s", result[0].Items[0].Field("arguments"), tc.want)
			}
		})
	}
}

func TestEnvelopeMatchesToolNamesAsWritten(t *testing.T) {
	t.Parallel()
	tool := parse(`{"type":"function","name":"","parameters":{"oneOf":[{}]}}`)
	call := parse(`{"type":"function_call","name":5,"arguments":"{}"}`)
	turns := []ir.Turn{{Kind: ir.AssistantTurn, Items: []*jsonx.Object{call}}}
	_, result, names, err := composition.EnvelopeRootToolSchemas(ir.Header{Tools: []*jsonx.Object{tool}}, turns)
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 1 || !names[""] {
		t.Fatalf("names = %v", names)
	}
	if result[0].Items[0].Field("arguments") != "{}" {
		t.Fatalf("arguments = %v", result[0].Items[0].Field("arguments"))
	}
}

func TestEnvelopeTracksNonStringToolNames(t *testing.T) {
	t.Parallel()
	tool := parse(`{"type":"function","name":5,"parameters":{"oneOf":[{}]}}`)
	call := parse(`{"type":"function_call","name":5,"arguments":"{}"}`)
	turns := []ir.Turn{{Kind: ir.AssistantTurn, Items: []*jsonx.Object{call}}}
	_, result, names, err := composition.EnvelopeRootToolSchemas(ir.Header{Tools: []*jsonx.Object{tool}}, turns)
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 1 || !names.Has(tool.Field("name")) {
		t.Fatalf("names = %v", names)
	}
	if got := result[0].Items[0].Field("arguments"); got != `{"arguments":{}}` {
		t.Fatalf("arguments = %v", got)
	}
}

func TestEnvelopeCollectsNamesBeforeWrapping(t *testing.T) {
	request := ir.Header{Tools: []*jsonx.Object{parse(`{"type":"function","name":"f","parameters":{"anyOf":[true],"$dynamicRef":"#"}}`), parse(`{"type":"function","name":"g","parameters":null}`)}}
	if _, _, _, err := composition.EnvelopeRootToolSchemas(request, nil); err == nil || err.Error() != "Cannot read properties of null (reading 'oneOf')" {
		t.Fatal(err)
	}
	request.Tools[0] = parse(`{"type":"function","name":"f","parameters":{"anyOf":[true]}}`)
	request.Tools[1] = parse(`{"type":"function","name":"f","parameters":{"type":"object"}}`)
	h, _, _, err := composition.EnvelopeRootToolSchemas(request, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range h.Tools {
		if ir.ValueAt(tool, ir.Path{"parameters", "properties", "arguments"}) == jsonx.Undefined {
			t.Fatal(encode(tool))
		}
	}
}

func TestEnvelopeDuplicateFunctionMissingParameters(t *testing.T) {
	request := ir.Header{Tools: []*jsonx.Object{parse(`{"type":"function","name":"f","parameters":{"oneOf":[{}]}}`), parse(`{"type":"function","name":"f"}`)}}
	_, _, _, err := composition.EnvelopeRootToolSchemas(request, nil)
	if err == nil || err.Error() != "Cannot read properties of undefined (reading 'type')" {
		t.Fatal(err)
	}
}
