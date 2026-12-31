package controlplane

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func TestBoundedIntegerOptionsInAPIAndManualModel(t *testing.T) {
	const overrides = `{"minMaxTokens":1e2,"budgetToEffortThresholds":{"lowMax":100.0,"mediumMax":2e2,"highMax":300.0}}`
	raw, err := jsonx.Parse(overrides)
	if err != nil {
		t.Fatal(err)
	}
	direct, err := zodx.Parse(t.Context(), OptionOverridesSchema, raw)
	if err != nil {
		t.Fatal(err)
	}
	model, err := jsonx.Parse(`{"upstreamModelId":"synthetic","endpoints":{"openaiChatCompletions":{}},"optionOverrides":` + overrides + `}`)
	if err != nil {
		t.Fatal(err)
	}
	validated, err := zodx.Parse(t.Context(), UpstreamModelSchema, model)
	if err != nil {
		t.Fatal(err)
	}
	opts, _ := validated.(*jsonx.Object).Object("optionOverrides")
	if !jsonx.Equal(direct, opts) {
		t.Fatal("manual model options differ from API canonical options")
	}
	encoded, err := jsonx.Encode(opts)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != `{"budgetToEffortThresholds":{"lowMax":100,"mediumMax":200,"highMax":300},"minMaxTokens":100}` {
		t.Fatalf("canonical %s", encoded)
	}
}
