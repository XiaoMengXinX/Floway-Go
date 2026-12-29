package upstreammeta

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestReadChatGPTSupportsDisabledReasoning(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, kind string
		data       any
		want       any
	}{
		{"different upstream", "custom", jsonx.NewObject(jsonx.M("supportsDisabledReasoning", 1)), nil},
		{"absent metadata", "chatgpt", nil, nil},
		{"non-object metadata", "chatgpt", true, nil},
		{"absent flag", "chatgpt", jsonx.NewObject(), nil},
		{"false", "chatgpt", jsonx.NewObject(jsonx.M("supportsDisabledReasoning", false)), false},
		{"true", "chatgpt", jsonx.NewObject(jsonx.M("supportsDisabledReasoning", true)), true},
		{"invalid", "chatgpt", jsonx.NewObject(jsonx.M("supportsDisabledReasoning", nil)), "Invalid supportsDisabledReasoning flag"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			flag, err := ReadChatGPTSupportsDisabledReasoning(tc.kind, tc.data)
			var got any
			if err != nil {
				if _, ok := err.(*jsonx.TypeError); !ok {
					t.Fatalf("error type %T", err)
				}
				got = err.Error()
			} else if flag != nil {
				got = *flag
			}
			if got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}
