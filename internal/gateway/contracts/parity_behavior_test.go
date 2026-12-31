package contracts

import (
	"math"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestExplicitNullUsage(t *testing.T) {
	q := jsonx.NewObject(jsonx.M("output_tokens", nil))
	_, err := OutputTokenQuantity(q)
	if err == nil || err.Error() != "Cannot read properties of null (reading 'length')" {
		t.Fatal(err)
	}
	merged, err := MergeUsageQuantities(q)
	if err != nil || merged.Field("output_tokens") != nil {
		t.Fatal(merged, err)
	}
	if _, err = MergeUsageQuantities(q, q); err == nil {
		t.Fatal("expected decimal error")
	}
}

func TestUnknownProtocolOverride(t *testing.T) {
	o := ClientSettingsOverrides{EarlyStreamResponse: &EarlyStreamOverride{PerProtocol: map[StreamingHTTPProtocol]bool{"bogus": true}}}
	got := ResolveClientSettings(&o, nil, nil).EarlyStreamResponse.ByProtocol
	if len(got) != len(StreamingHTTPProtocols) {
		t.Fatal(got)
	}
	for _, protocol := range StreamingHTTPProtocols {
		if value, present := got[protocol]; !present || value.Value || value.Source != DefaultScope {
			t.Fatalf("%s: unexpected early-stream setting: %+v", protocol, value)
		}
	}
	if text, ok := o.Serialize(); ok {
		t.Fatal(text)
	}
}

func TestInfiniteUpperBeforeUnbounded(t *testing.T) {
	p, err := PercentileFromBuckets([]HistogramBucket{{Lower: 10, Count: 1}, {Upper: new(math.Inf(1)), Count: 1}}, .5)
	if err != nil || p == nil || !math.IsInf(*p, 1) {
		t.Fatal(p, err)
	}
}

func TestRawNumberPreferences(t *testing.T) {
	n, err := jsonx.RawNumber("9007199254740993")
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseUserPreferences(n)
	if err != nil || got != DefaultUserPreferences() {
		t.Fatal(got, err)
	}
}

func TestNaNUpperKeepsOrder(t *testing.T) {
	p, err := PercentileFromBuckets([]HistogramBucket{{Upper: new(4.0), Count: 1}, {Upper: new(math.NaN()), Count: 1}}, .5)
	if err != nil || p == nil || *p != 2 {
		t.Fatal(p, err)
	}
}
func TestPercentileWithUnorderedBound(t *testing.T) {
	var bs []HistogramBucket
	for _, u := range []float64{5, 4, math.NaN(), 3, 2} {
		bs = append(bs, HistogramBucket{Upper: &u, Count: 1})
	}
	if p, err := PercentileFromBuckets(bs, .2); err != nil || p == nil || *p != 1 {
		t.Fatal(p, err)
	}
}

func TestChatReasoningSettingsScopes(t *testing.T) {
	global, err := ParseClientSettingsOverrides(jsonx.NewObject(
		jsonx.M("openaiChatCompletionsReasoningTextField", "reasoning_content"),
		jsonx.M("openaiChatCompletionsRoundTripSidecar", "thinking_blocks"),
		jsonx.M("openaiChatCompletionsNormalizeSameProtocolReasoning", true),
	))
	if err != nil {
		t.Fatal(err)
	}
	user, err := ParseClientSettingsOverrides(jsonx.NewObject(jsonx.M("openaiChatCompletionsRoundTripSidecar", "off")))
	if err != nil {
		t.Fatal(err)
	}
	key, err := ParseClientSettingsOverrides(jsonx.NewObject(jsonx.M("openaiChatCompletionsNormalizeSameProtocolReasoning", false)))
	if err != nil {
		t.Fatal(err)
	}
	r := ResolveClientSettings(&global, &user, &key)
	if r.OpenAIChatCompletionsReasoningTextField != (Sourced[string]{"reasoning_content", GlobalScope}) || r.OpenAIChatCompletionsRoundTripSidecar != (Sourced[string]{"off", UserScope}) || r.OpenAIChatCompletionsNormalizeSameProtocolReasoning != (Sourced[bool]{false, KeyScope}) {
		t.Fatalf("unexpected settings: %v", r.Object())
	}
	for _, bad := range []*jsonx.Object{jsonx.NewObject(jsonx.M("openaiChatCompletionsReasoningTextField", "other")), jsonx.NewObject(jsonx.M("openaiChatCompletionsRoundTripSidecar", "other")), jsonx.NewObject(jsonx.M("openaiChatCompletionsNormalizeSameProtocolReasoning", "false"))} {
		if _, err := ParseClientSettingsOverrides(bad); err == nil {
			t.Fatalf("accepted invalid setting %v", bad)
		}
	}
}

func TestClientSettingsOverrideOrder(t *testing.T) {
	input := jsonx.NewObject(jsonx.M("openaiChatCompletionsReasoningTextField", "reasoning"), jsonx.M("anthropicMessagesSafeguardsModels", jsonx.NewArray("m")))
	settings, err := ParseClientSettingsOverrides(input)
	if err != nil {
		t.Fatal(err)
	}
	if keys := settings.Object().Keys(); len(keys) != 2 || keys[0] != "anthropicMessagesSafeguardsModels" {
		t.Fatalf("override order = %v", keys)
	}
	input.Set("openaiChatCompletionsReasoningTextField", "bad")
	input.Set("anthropicMessagesSafeguardsModels", true)
	if _, err := ParseClientSettingsOverrides(input); err == nil || err.Error() != "clientSettings.anthropicMessagesSafeguardsModels must be an array" {
		t.Fatalf("first validation error = %v", err)
	}
}
