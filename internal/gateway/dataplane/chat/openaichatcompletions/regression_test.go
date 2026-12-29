package openaichatcompletions

import (
	"strings"
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestBillableUsageReadsCacheOnlyFromPromptDetails(t *testing.T) {
	usage := j.NewObject(j.M("prompt_tokens", j.Int(100)), j.M("completion_tokens", j.Int(20)),
		j.M("total_tokens", j.Int(120)), j.M("cached_tokens", j.Int(40)))
	bill, err := billableUsageFromUsage(usage, nil)
	if err != nil {
		t.Fatal(err)
	}
	if input, _ := j.ReadFinite(bill.Field("input")); input != 100 {
		t.Errorf("input = %v, want 100", input)
	}
	if read, _ := j.ReadFinite(bill.Field("cacheRead")); read != 0 {
		t.Errorf("cacheRead = %v, want 0", read)
	}
}

func TestNormalizeOutboundRejectsNonArrayMessages(t *testing.T) {
	for _, test := range []struct {
		name string
		run  func(*j.Object) error
		want string
	}{
		{"DeepSeek missing", func(o *j.Object) error { _, err := NormalizeVendorDeepSeekOutbound(o); return err }, "Cannot read properties of undefined (reading 'map')"},
		{"DeepSeek null", func(o *j.Object) error {
			_, err := NormalizeVendorDeepSeekOutbound(j.NewObject(j.M("messages", nil)))
			return err
		}, "Cannot read properties of null (reading 'map')"},
		{"DeepSeek object", func(o *j.Object) error {
			_, err := NormalizeVendorDeepSeekOutbound(j.NewObject(j.M("messages", j.NewObject())))
			return err
		}, "next.messages.map is not a function"},
		{"Mistral missing", func(o *j.Object) error { _, err := NormalizeVendorMistralOutbound(o); return err }, "Cannot read properties of undefined (reading 'map')"},
		{"Mistral null", func(o *j.Object) error {
			_, err := NormalizeVendorMistralOutbound(j.NewObject(j.M("messages", nil)))
			return err
		}, "Cannot read properties of null (reading 'map')"},
		{"Mistral object", func(o *j.Object) error {
			_, err := NormalizeVendorMistralOutbound(j.NewObject(j.M("messages", j.NewObject())))
			return err
		}, "payload.messages.map is not a function"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := test.run(j.NewObject())
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("got %v, want %q", err, test.want)
			}
		})
	}
}

func TestRewriteDeepSeekInboundDeltasRejectsMissingDelta(t *testing.T) {
	for _, chunk := range []*j.Object{
		j.NewObject(j.M("choices", j.NewArray(j.NewObject(j.M("delta", nil))))),
		j.NewObject(j.M("choices", j.NewArray(j.NewObject()))),
	} {
		_, err := RewriteDeepSeekInboundDeltas(chunk)
		if err == nil || !strings.Contains(err.Error(), "reading 'reasoning_content'") {
			t.Errorf("got %v, want reasoning_content TypeError", err)
		}
	}
	if _, err := RewriteDeepSeekInboundDeltas(j.NewObject(j.M("choices", j.NewArray(nil)))); err == nil || !strings.Contains(err.Error(), "reading 'delta'") {
		t.Errorf("null choice: got %v, want reading delta TypeError", err)
	}
	chunk := j.NewObject(j.M("choices", j.NewArray(j.NewObject(j.M("delta", j.Int(5))))))
	got, err := RewriteDeepSeekInboundDeltas(chunk)
	if err != nil || got != chunk {
		t.Errorf("numeric delta: got %v, want unchanged chunk", err)
	}
}
