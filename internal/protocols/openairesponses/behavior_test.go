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
	var names []string
	transform := func(v jsonx.Value) (jsonx.Value, error) {
		name, _ := v.(*jsonx.Object).String("name")
		names = append(names, name)
		return v, nil
	}
	_, err := openairesponses.MapTools(parse(t, `{"input":[{"type":"additional_tools","tools":[{"name":"nested"}]}],"tools":[{"name":"root"}]}`), transform)
	if err != nil || strings.Join(names, ",") != "nested,root" {
		t.Fatalf("%v, %v", names, err)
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
