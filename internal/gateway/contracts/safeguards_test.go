package contracts_test

import (
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestSafeguardSettings(t *testing.T) {
	const key = "anthropicMessagesSafeguardsModels"
	for _, tc := range []struct {
		raw     any
		message string
	}{{true, "clientSettings." + key + " must be an array"}, {j.NewArray("a", "["), "clientSettings." + key + "[1] must be a non-empty regular expression"}} {
		if _, err := contracts.ParseClientSettingsOverrides(j.NewObject(j.M(key, tc.raw))); err == nil || err.Error() != tc.message {
			t.Fatalf("got %v", err)
		}
	}
	parse := func(patterns ...any) *contracts.ClientSettingsOverrides {
		v, err := contracts.ParseClientSettingsOverrides(j.NewObject(j.M(key, j.NewArray(patterns...))))
		if err != nil {
			t.Fatal(err)
		}
		return &v
	}
	global, user, apiKey := parse("global"), parse("b", "a|b"), parse()
	s := contracts.ResolveClientSettings(global, user, nil)
	ids, err := contracts.MatchModelPatterns(t.Context(), []string{"a", "ab", "b", "a"}, s.AnthropicMessagesSafeguardsModels.Value)
	if err != nil || !slices.Equal(ids, []contracts.ModelPatternMatch{{PatternIndex: 0, ModelID: "b"}, {PatternIndex: 1, ModelID: "a"}}) {
		t.Fatal(ids, err)
	}
	for _, settings := range []contracts.ClientSettings{contracts.ResolveClientSettings(nil, nil, nil), contracts.ResolveClientSettings(global, user, apiKey)} {
		if v := settings.AnthropicMessagesSafeguardsModels.Value; v == nil || len(v) != 0 {
			t.Fatal(v)
		}
	}
}
