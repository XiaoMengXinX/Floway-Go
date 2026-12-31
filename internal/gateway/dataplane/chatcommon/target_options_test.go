package chatcommon

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"testing"
)

func targetOptionModel(source core.ProtocolOp, configured string, allowed ...core.ProtocolOp) *j.Object {
	endpoints := j.NewObject()
	for _, op := range allowed {
		endpoints.Set(string(op), j.NewObject())
	}
	return j.NewObject(j.M("endpoints", endpoints), j.M("options", j.NewObject(j.M(string(source)+"TargetProtocol", configured))))
}
func TestChatTargetProtocolOverrides(t *testing.T) {
	t.Parallel()
	for _, order := range [][]core.ProtocolOp{
		{core.OpenAIChatCompletions, core.AnthropicMessages, core.OpenAIResponses, core.GeminiGenerateContent},
		{core.OpenAIResponses, core.AnthropicMessages, core.OpenAIChatCompletions, core.GeminiGenerateContent},
		{core.AnthropicMessages, core.OpenAIResponses, core.OpenAIChatCompletions, core.GeminiGenerateContent},
		{core.GeminiGenerateContent, core.OpenAIChatCompletions, core.AnthropicMessages, core.OpenAIResponses},
	} {
		t.Run(string(order[0]), func(t *testing.T) {
			picker := ChatTargetPicker(order)
			native, first, second, third := order[0], order[1], order[2], order[3]
			for _, tc := range []struct {
				name, configured string
				allowed          []core.ProtocolOp
				want             core.ProtocolOp
			}{
				{"native", string(third), order, native}, {"auto", "auto", order[1:], first}, {"preferred", string(second), order[1:], second}, {"third", string(third), order[1:], third}, {"unavailable", string(third), []core.ProtocolOp{first, second}, first}, {"invalid", "unknown", []core.ProtocolOp{first}, first}, {"none", string(second), nil, ""},
			} {
				t.Run(tc.name, func(t *testing.T) {
					m := targetOptionModel(native, tc.configured, tc.allowed...)
					got, err := picker.Pick(m)
					if got != tc.want || (err == nil) != (tc.want != "") || picker.CanServe(m) != (tc.want != "") {
						t.Fatalf("target=%s want=%s err=%v", got, tc.want, err)
					}
				})
			}
		})
	}
}
func TestCountTargetProtocolOverrides(t *testing.T) {
	const kind = "test-unregistered-count-kind"
	for _, order := range [][]core.ProtocolOp{{core.OpenAIResponses, core.AnthropicMessages, core.GeminiGenerateContent}, {core.AnthropicMessages, core.OpenAIResponses, core.GeminiGenerateContent}, {core.GeminiGenerateContent, core.AnthropicMessages, core.OpenAIResponses}} {
		source, first, second := order[0], order[1], order[2]
		for _, tc := range []struct {
			configured string
			allowed    []core.ProtocolOp
			want       core.ProtocolOp
		}{
			{string(second), order, source}, {"auto", order[1:], first}, {string(second), order[1:], second}, {string(second), []core.ProtocolOp{first}, first}, {string(core.OpenAIChatCompletions), []core.ProtocolOp{first, core.OpenAIChatCompletions}, first},
		} {
			if got := PickTokenCountTarget(kind, targetOptionModel(source, tc.configured, tc.allowed...), source); got != tc.want {
				t.Fatalf("source=%s got=%s want=%s", source, got, tc.want)
			}
		}
	}
}
