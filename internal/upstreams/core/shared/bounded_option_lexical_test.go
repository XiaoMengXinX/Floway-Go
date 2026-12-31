package shared_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestBoundedIntegerOptionLexicalTokens(t *testing.T) {
	for _, text := range []string{
		`{"minMaxTokens":100.0,"budgetToEffortThresholds":{"lowMax":1e2,"mediumMax":200.0,"highMax":3e2}}`,
		`{"minMaxTokens":1e2,"budgetToEffortThresholds":{"highMax":3e2,"lowMax":100.0,"mediumMax":2e2}}`,
	} {
		raw, err := jsonx.Parse(text)
		if err != nil {
			t.Fatal(err)
		}
		out, err := shared.NormalizeOptionOverrides(raw)
		if err != nil {
			t.Fatal(err)
		}
		got, err := jsonx.Encode(out)
		if err != nil {
			t.Fatal(err)
		}
		const want = `{"budgetToEffortThresholds":{"lowMax":100,"mediumMax":200,"highMax":300},"minMaxTokens":100}`
		if string(got) != want {
			t.Fatalf("canonical got %s, want %s", got, want)
		}
	}
	for _, text := range []string{
		`{"minMaxTokens":100.5}`, `{"minMaxTokens":100.00000000000000001}`, `{"minMaxTokens":1e7}`,
		`{"budgetToEffortThresholds":{"lowMax":100.00000000000000001,"mediumMax":200,"highMax":300}}`,
		`{"budgetToEffortThresholds":{"lowMax":1e2,"mediumMax":2e2,"highMax":1e8}}`,
		`{"budgetToEffortThresholds":{"lowMax":1e2,"mediumMax":100.0,"highMax":3e2}}`,
	} {
		raw, err := jsonx.Parse(text)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = shared.ParseOptionOverridesWire(raw); err == nil {
			t.Fatalf("invalid option accepted: %s", text)
		}
	}
}
