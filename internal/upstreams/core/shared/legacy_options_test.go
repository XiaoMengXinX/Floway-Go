package shared

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"testing"
)

func TestEpoch1DialectRoundTrip(t *testing.T) {
	for _, dialect := range []string{"standard", "deepseek", "qwen", "mistral"} {
		t.Run(dialect, func(t *testing.T) {
			legacy := jsonx.NewObject(jsonx.M("vendorDialect", dialect), jsonx.M("stripPromptCacheKey", true))
			atomic, err := ExpandEpoch1Dialect(legacy)
			if err != nil || atomic.Has("vendorDialect") || atomic.Len() != 6 {
				t.Fatalf("atomic=%v err=%v", atomic, err)
			}
			out, err := ProjectEpoch1Dialect(atomic)
			if err != nil || out.Len() != 2 || out.Field("vendorDialect") != dialect || out.Field("stripPromptCacheKey") != true {
				t.Fatalf("projection=%v err=%v", out, err)
			}
		})
	}
	for _, bad := range []*jsonx.Object{
		jsonx.NewObject(jsonx.M("openaiChatCompletionsMaxTokensParam", "max_tokens")),
		jsonx.NewObject(jsonx.M("vendorDialect", "deepseek"), jsonx.M("openaiChatCompletionsMaxTokensParam", "max_completion_tokens")),
	} {
		if _, err := ProjectEpoch1Dialect(bad); err == nil {
			t.Fatal("unrepresentable projection accepted")
		}
	}
	sparse := jsonx.NewObject(jsonx.M("stripPromptCacheKey", true))
	out, err := ExpandEpoch1Dialect(sparse)
	if err != nil || out.Len() != 1 {
		t.Fatal("sparse override changed")
	}
	got := ResolveEpoch1EffectiveOptions(jsonx.NewObject(jsonx.M("vendorDialect", "mistral")), jsonx.NewObject(jsonx.M("vendorDialect", "deepseek")))
	if got.Field("vendorDialect") != "deepseek" || got.Has("openaiChatCompletionsMaxTokensParam") {
		t.Fatal("epoch1 resolution changed")
	}
}
