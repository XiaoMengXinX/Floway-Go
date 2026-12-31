package openaichatcompletions

import (
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestSynthesizeReasoningSummaryValues(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, payload, errMsg string
	}{
		{"missing summary", `{"messages":[{"role":"assistant","content":"hi","reasoning_items":[{"type":"reasoning"}]}]}`, ""},
		{"null summary", `{"messages":[{"role":"assistant","content":"hi","reasoning_items":[{"summary":null}]}]}`, ""},
		{"non-array summary", `{"messages":[{"role":"assistant","content":"hi","reasoning_items":[{"summary":5}]}]}`, "item.summary?.map is not a function"},
		{"null item", `{"messages":[{"role":"assistant","content":"hi","reasoning_items":[null]}]}`, "Cannot read properties of null (reading 'summary')"},
		{"number item", `{"messages":[{"role":"assistant","content":"hi","reasoning_items":[5]}]}`, ""},
	} {
		value, err := j.Parse(tc.payload)
		if err != nil {
			t.Fatal(err)
		}
		_, err = NormalizeVendorDeepSeekOutbound(value.(*j.Object))
		if tc.errMsg == "" {
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
		} else if err == nil || err.Error() != tc.errMsg {
			t.Fatalf("%s: got %v, want %q", tc.name, err, tc.errMsg)
		}
	}
}

func TestVendorShapeErrors(t *testing.T) {
	_, err := NormalizeVendorDeepSeekOutbound(fields("messages", j.NewArray(fields("role", "assistant", "reasoning_items", "x"))))
	if err == nil || err.Error() != "items.flatMap is not a function" {
		t.Fatal(err)
	}
	_, err = RewriteDeepSeekInboundDeltas(fields())
	if err == nil || err.Error() != "Cannot read properties of undefined (reading 'map')" {
		t.Fatal(err)
	}
	_, err = ApplyRoleCompatibility(fields("messages", fields()), fields("instructionRole", "system"))
	if err == nil || err.Error() != "payload.messages.map is not a function" {
		t.Fatal(err)
	}
	m, err := NormalizeVendorMistralOutbound(fields("messages", j.NewArray(fields("role", j.NewArray("user"), "x", j.Int(1)))))
	if err != nil || object(array(m, "messages").At(0)).Has("x") {
		t.Fatal(m, err)
	}
	usage, err := NormalizeUsageObject(fields("cached_tokens", j.Int(2), "prompt_tokens_details", j.NewArray(j.Int(7))), false, "", "auto")
	if err != nil || child(usage, "prompt_tokens_details").Field("0") != j.Int(7) {
		t.Fatal(usage, err)
	}
}

func TestMalformedChatFields(t *testing.T) {
	for _, raw := range []any{fields(), "", fields("length", j.Int(0))} {
		got, err := rewriteDeepSeekOutboundMessage(fields("role", "assistant", "reasoning_items", raw))
		if err != nil || got.Len() != 1 {
			t.Fatal(got, err)
		}
	}
	got, err := narrowMistralMessage(fields("role", j.NewArray("assistant"), "tool_calls", j.NewArray(fields("x", j.Int(1)))))
	if err != nil || !object(array(object(got), "tool_calls").At(0)).Has("x") {
		t.Fatal(got, err)
	}
	_, err = ApplyRoleCompatibility(fields("messages", nil), fields("instructionRole", "user"))
	if err == nil || err.Error() != "Cannot read properties of null (reading '0')" {
		t.Fatal(err)
	}
	err = normalizeEvents(false, "", "auto")(fields("usage", fields("prompt_tokens", j.Int(0), "completion_tokens", j.Int(0), "total_tokens", j.Int(0))), nil)
	if err == nil || err.Error() != "Cannot read properties of undefined (reading 'length')" {
		t.Fatal(err)
	}
}

func TestNormalizeDropsNegativeLengthWithZeroUsage(t *testing.T) {
	event := fields("choices", fields("length", j.Int(-1)), "usage", fields("prompt_tokens", j.Int(0), "completion_tokens", j.Int(0), "total_tokens", j.Int(0)))
	if err := normalizeEvents(false, "", "auto")(event, nil); err != nil {
		t.Fatal(err)
	}
}
