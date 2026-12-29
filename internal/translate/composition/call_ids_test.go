package composition_test

import (
	"errors"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
)

func TestResultWithNullCallID(t *testing.T) {
	t.Parallel()
	turns := []ir.Turn{
		{Kind: ir.AssistantTurn, Items: []*jsonx.Object{parse(`{"type":"function_call","name":"f","arguments":"{}"}`)}},
		{Kind: ir.ClientTurn, Items: []*jsonx.Object{parse(`{"type":"tool_result","name":"f","call_id":null,"output":"{}"}`)}},
	}
	_, err := composition.AssignCallIDs(turns, composition.CallIDOptions[struct{}]{})
	if err == nil || err.Error() != "Cannot translate a tool result answering 'null': no call of this conversation states that id." {
		t.Fatalf("unexpected result match: %v", err)
	}
}

func TestGeneratedCallIDName(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		item      string
		maxLength *int
		wantID    string
		wantError string
	}{
		{`{"type":"function_call"}`, nil, "undefined_call_1", ""},
		{`{"type":"function_call"}`, new(64), "", "Cannot read properties of undefined (reading 'slice')"},
		{`{"type":"function_call","call_id":"given"}`, new(64), "given", ""},
		{`{"type":"function_call","name":null}`, nil, "null_call_1", ""},
		{`{"type":"function_call","name":null}`, new(64), "", "Cannot read properties of null (reading 'slice')"},
		{`{"type":"function_call","name":{"toString":1}}`, nil, "", "Cannot convert object to primitive value"},
		{`{"type":"function_call","name":["a","b"]}`, new(8), "a_call_1", ""},
		{`{"type":"function_call","name":"abc"}`, new(0), "_call_1", ""},
		{`{"type":"function_call","name":"abc"}`, new(-1), "_call_1", ""},
	} {
		turns := []ir.Turn{{Kind: ir.AssistantTurn, Items: []*jsonx.Object{parse(tc.item)}}}
		assigned, err := composition.AssignCallIDs(turns, composition.CallIDOptions[struct{}]{MaxGeneratedLength: tc.maxLength})
		if tc.wantError != "" {
			if _, ok := errors.AsType[*jsonx.TypeError](err); !ok || err.Error() != tc.wantError {
				t.Errorf("%s: got %v, want TypeError %q", tc.item, err, tc.wantError)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if id := assigned[0].Items[0].Field("call_id"); id != tc.wantID {
			t.Errorf("%s: got %v, want %q", tc.item, id, tc.wantID)
		}
	}
}

func TestCallIDWireValues(t *testing.T) {
	t.Parallel()
	ids := []jsonx.Value{"0", jsonx.Int(0), false, jsonx.NewArray(), parse(`{"toString":1}`)}
	calls := ir.Turn{Kind: ir.AssistantTurn}
	results := ir.Turn{Kind: ir.ClientTurn}
	for i, id := range ids {
		calls.Items = append(calls.Items, jsonx.NewObject(jsonx.M("type", "function_call"), jsonx.M("name", "f"), jsonx.M("call_id", id)))
		results.Items = append(results.Items, jsonx.NewObject(jsonx.M("type", "tool_result"), jsonx.M("call_id", ids[len(ids)-1-i])))
	}
	calls.Items = append(calls.Items, parse(`{"type":"custom_tool_call","name":"g","call_id":null}`))
	matches := 0
	got, err := composition.AssignCallIDs([]ir.Turn{calls, results}, composition.CallIDOptions[struct{}]{
		OnMatch: func(result *jsonx.Object, call composition.MatchedCall[struct{}]) {
			want := len(ids) - 1 - matches
			if call.Order != want || call.CallID != ids[want] || result.Field("call_id") != ids[want] {
				t.Errorf("match %d: got %+v, result %s", matches, call, encode(result))
			}
			matches++
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if matches != len(ids) {
		t.Fatalf("got %d matches, want %d", matches, len(ids))
	}
	for i, id := range ids {
		if got[0].Items[i].Field("call_id") != id {
			t.Errorf("call %d changed: %s", i, encode(got[0].Items[i]))
		}
	}
	if id := got[0].Items[len(ids)].Field("call_id"); id != "g_call_1" {
		t.Errorf("generated ID = %v", id)
	}
}
