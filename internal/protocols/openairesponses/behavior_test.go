package openairesponses_test

import (
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
)

func TestUndefinedMembers(t *testing.T) {
	obj := jsonx.NewObject()
	obj.Define("x", jsonx.Undefined)
	stream := &recordingStream{}
	if err := openairesponses.WriteValue(stream, obj); err != nil || stream.Finalize() != "0607" {
		t.Fatalf("framing %v, %v", stream.Finalize(), err)
	}
	for _, key := range []string{"type", "phase"} {
		item := parse(t, `{"role":"user","content":"a"}`)
		item.Define(key, jsonx.Undefined)
		_, payload, err := openairesponses.CanonicalizePayload(jsonx.NewObject(jsonx.M("model", "m"), jsonx.M("input", jsonx.NewArray(item))))
		if err != nil {
			t.Fatal(err)
		}
		input, _ := payload.Array("input")
		if input.At(0).(*jsonx.Object).Field("type") != "message" {
			t.Errorf("undefined %s: %v", key, payload)
		}
	}
}

func TestHistoryUndefinedMembers(t *testing.T) {
	digest := func(extra bool) string {
		item := parse(t, `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"a"}]}`)
		if extra {
			item.Define("x", jsonx.Undefined)
			parts, _ := item.Array("content")
			parts.At(0).(*jsonx.Object).Define("x", jsonx.Undefined)
		}
		next := parse(t, `{"type":"message","role":"assistant","content":"b"}`)
		h := recordingHasher{}
		state, err := openairesponses.NewHistoryState(nil).Advance(h, []*jsonx.Object{item, next})
		if err != nil {
			t.Fatal(err)
		}
		result, err := state.Finalize(h)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if digest(true) != digest(false) {
		t.Error("undefined members changed history")
	}
}

func TestMapToolsOrder(t *testing.T) {
	payload := parse(t, `{
 "input":[
  {"type":"additional_tools","tools":[{"name":"nested"},{"name":"second"}]},
  {"type":"tool_search_output","tools":[{"name":"search"}]}
 ],
 "tools":[{"name":"root"}]
 }`)
	lazy := jsonx.NewText(jsonx.BlobChunk(jsonx.BlobRef{FileKey: "mask", Encoding: jsonx.BlobUTF8}))
	tools, _ := payload.Array("tools")
	tools.At(0).(*jsonx.Object).Set("input_image_mask", jsonx.NewObject(jsonx.M("image_url", lazy)))
	collected, err := openairesponses.CollectTools(payload)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range collected {
		name, _ := tool.(*jsonx.Object).String("name")
		names = append(names, name)
	}
	if strings.Join(names, ",") != "root,nested,second,search" {
		t.Fatal(names)
	}
	names = nil
	transform := func(v jsonx.Value, index int, array *jsonx.Array) (jsonx.Value, error) {
		if array.At(index) != v {
			t.Fatalf("unexpected tool at index %d", index)
		}
		name, _ := v.(*jsonx.Object).String("name")
		names = append(names, name)
		return v, nil
	}
	mapped, err := openairesponses.MapTools(payload, transform)
	if err != nil || strings.Join(names, ",") != "nested,second,search,root" {
		t.Fatalf("%v, %v", names, err)
	}
	mappedTools, _ := mapped.Array("tools")
	if mappedTools.At(0) != collected[0] || !jsonx.ContainsLazyText(mappedTools) {
		t.Fatal("expected original tool with lazy mask")
	}
	_, err = openairesponses.MapTools(parse(t, `{"input":[{"type":"additional_tools","tools":{}}]}`), transform)
	checkTypeError(t, err, "tools.map is not a function")
}

func TestSequencePrecision(t *testing.T) {
	frames, _ := sseSource(t, `{"type":"error","sequence_number":9007199254740991}`, `{"type":"error"}`, `{"type":"error"}`, "[DONE]")
	var numbers []string
	for event, err := range openairesponses.DecodeStream(t.Context(), frames) {
		if err != nil {
			t.Fatal(err)
		}
		numbers = append(numbers, common.JSONText(event.Field("sequence_number")))
	}
	if strings.Join(numbers, ",") != "9007199254740991,9007199254740992,9007199254740992" {
		t.Fatal(numbers)
	}
}

func TestReplayUnchangedCustomToolOutput(t *testing.T) {
	item := parse(t, `{"type":"custom_tool_call_output","call_id":"c","output":"ok"}`)
	replay, err := openairesponses.ToInputItem(item)
	if err != nil || replay != item {
		t.Fatalf("expected unchanged item to be reused, got %p, want %p, err %v", replay, item, err)
	}
}

func TestShellOutputEntryCopy(t *testing.T) {
	item := parse(t, `{"type":"shell_call_output","output":[{"x":1}]}`)
	replay, err := openairesponses.ToInputItem(item)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := item.Array("output")
	after, _ := replay.Array("output")
	if before.At(0) == after.At(0) {
		t.Error("shared output entry")
	}
}

func TestArgumentObjectLength(t *testing.T) {
	for _, tc := range []struct {
		length jsonx.Value
		delta  bool
	}{
		{jsonx.Int(1), true}, {"1", true}, {"x", false}, {jsonx.Int(-1), false},
	} {
		args := jsonx.NewObject(jsonx.M("length", tc.length))
		item := jsonx.NewObject(jsonx.M("type", "function_call"), jsonx.M("id", "f"), jsonx.M("arguments", args))
		result := jsonx.NewObject(jsonx.M("status", "completed"), jsonx.M("output", jsonx.NewArray(item)))
		events, err := openairesponses.ResultToEvents(result, openairesponses.ExpandOptions{})
		done := 3
		if tc.delta {
			done++
		}
		if err != nil || len(events) != done+3 || events[done].Field("type") != "response.function_call_arguments.done" || (tc.delta && events[3].Field("type") != "response.function_call_arguments.delta") {
			t.Errorf("length=%v: events=%v, err=%v", tc.length, events, err)
		}
	}
}

func TestCanonicalizeLazyText(t *testing.T) {
	lazy := jsonx.NewText(jsonx.BlobChunk(jsonx.BlobRef{FileKey: "prompt", Encoding: jsonx.BlobUTF8, RawByteLength: 10, TextByteLength: 10, JSONEscapedByteLength: 10}))
	message := func(content jsonx.Value) *jsonx.Object {
		return jsonx.NewObject(jsonx.M("role", "user"), jsonx.M("content", content))
	}
	parts := jsonx.NewArray()
	for _, field := range []struct{ kind, key string }{
		{"input_text", "text"}, {"output_text", "text"}, {"input_image", "image_url"}, {"input_audio", "audio_url"},
	} {
		parts.Append(jsonx.NewObject(jsonx.M(field.key, lazy), jsonx.M("type", field.kind)))
	}
	for _, input := range []jsonx.Value{lazy, jsonx.NewArray(message(lazy), message(parts))} {
		req := jsonx.NewObject(jsonx.M("model", "m"), jsonx.M("instructions", lazy), jsonx.M("input", input))
		model, payload, err := openairesponses.CanonicalizePayload(req)
		if err != nil || model != "m" || payload.Has("model") || payload.Field("instructions") != lazy {
			t.Fatalf("canonicalize: %v, %v", payload, err)
		}
		items, _ := payload.Array("input")
		want := []jsonx.Value{lazy}
		if input != lazy {
			want = append(want, parts)
		}
		if items.Len() != len(want) {
			t.Fatalf("got %d messages", items.Len())
		}
		for i, content := range want {
			item := items.At(i).(*jsonx.Object)
			if item.Field("content") != content || item.Field("type") != "message" || item.Field("role") != "user" {
				t.Errorf("message %d: %v", i, item)
			}
		}
	}
}
