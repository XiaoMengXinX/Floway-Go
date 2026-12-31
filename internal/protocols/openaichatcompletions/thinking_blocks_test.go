package openaichatcompletions

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"testing"
)

func TestThinkingBlockFidelity(t *testing.T) {
	parse := func(source string) jsonx.Value {
		t.Helper()
		value, err := jsonx.Parse(source)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	first := parse(`[{"type":"thinking","index":0,"thinking":"one ","signature":"first"}]`)
	second := parse(`[{"type":"thinking","index":0,"thinking":"two","signature":"second"},{"type":"redacted_thinking","data":"opaque"},{"type":"redacted_thinking","data":"opaque2"}]`)
	want := parse(`[{"type":"thinking","index":0,"thinking":"one two","signature":"first"},{"type":"redacted_thinking","data":"opaque"},{"type":"redacted_thinking","data":"opaque2"}]`)
	if got := accumulateReasoningBlocks(first, second, true); !jsonx.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := accumulateReasoningBlocks(first, "raw-vendor-value", true); got != "raw-vendor-value" {
		t.Fatalf("nonarray %v", got)
	}
}
