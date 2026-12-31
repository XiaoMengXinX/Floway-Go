package chatcommon

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"regexp"
	"testing"
)

func TestCommonShapeOptions(t *testing.T) {
	t.Parallel()
	opts := obj(t, `{"mergeConsecutiveSameRole":true,"minMaxTokens":128}`)
	for _, tc := range []struct {
		api         core.ProtocolOp
		input, want string
	}{
		{core.OpenAIChatCompletions, `{"messages":[{"role":"user","content":"a"},{"role":"user","content":"b"},{"role":"tool","content":"c","tool_call_id":"1"},{"role":"tool","content":"d","tool_call_id":"2"},{"role":"assistant","content":"e","name":"x"},{"role":"assistant","content":"f","name":"y"}],"max_tokens":64,"max_completion_tokens":256}`, `{"messages":[{"role":"user","content":"a\n\nb"},{"role":"tool","content":"c","tool_call_id":"1"},{"role":"tool","content":"d","tool_call_id":"2"},{"role":"assistant","content":"e","name":"x"},{"role":"assistant","content":"f","name":"y"}],"max_tokens":128,"max_completion_tokens":256}`},
		{core.OpenAIResponses, `{"input":[{"type":"message","role":"user","id":"one","status":"completed","content":"a"},{"type":"message","role":"user","content":"b"},{"type":"function_call_output","call_id":"c","output":"x"},{"type":"message","role":"user","content":"c","phase":"commentary"},{"type":"message","role":"user","content":"d"}],"max_output_tokens":32}`, `{"input":[{"type":"message","role":"user","content":"a\n\nb"},{"type":"function_call_output","call_id":"c","output":"x"},{"type":"message","role":"user","content":"c","phase":"commentary"},{"type":"message","role":"user","content":"d"}],"max_output_tokens":128}`},
		{core.AnthropicMessages, `{"messages":[{"role":"user","content":"a"},{"role":"user","content":[{"type":"text","text":"b"}]},{"role":"user","content":"c","clear_at":"next"},{"role":"user","content":"d","output_config":{}}],"max_tokens":1}`, `{"messages":[{"role":"user","content":[{"type":"text","text":"a"},{"type":"text","text":"b"}]},{"role":"user","content":"c","clear_at":"next"},{"role":"user","content":"d","output_config":{}}],"max_tokens":128}`},
		{core.GeminiGenerateContent, `{"contents":[{"parts":[{"text":"a"}]},{"role":"user","parts":[{"text":"b"}]},{"role":"model","parts":[{"text":"c"}]}],"generationConfig":{"maxOutputTokens":1,"temperature":0.2}}`, `{"contents":[{"parts":[{"text":"a"},{"text":"b"}]},{"role":"model","parts":[{"text":"c"}]}],"generationConfig":{"maxOutputTokens":128,"temperature":0.2}}`},
	} {
		t.Run(string(tc.api), func(t *testing.T) {
			input := obj(t, tc.input)
			out := ApplyMinMaxTokens(MergeConsecutiveMessages(input, opts, tc.api), opts, tc.api)
			if !j.Equal(out, obj(t, tc.want)) || !j.Equal(input, obj(t, tc.input)) {
				t.Fatal("shape mismatch or original mutated")
			}
			empty := j.NewObject()
			if PrefixCacheBreak(input, empty, tc.api) != input || MergeConsecutiveMessages(input, empty, tc.api) != input || ApplyMinMaxTokens(input, empty, tc.api) != input || ApplyMinMaxTokens(empty, opts, tc.api) != empty {
				t.Fatal("default path modified")
			}
		})
	}
}
func TestCachePrefixPreservesLazyText(t *testing.T) {
	opts := obj(t, `{"forceBreakPrefixCache":true}`)
	lazy := j.NewText(j.InlineChunk("original"), j.BlobChunk(j.BlobRef{FileKey: "synthetic", Encoding: j.BlobUTF8, TextByteLength: 8, RawByteLength: 8, JSONEscapedByteLength: 8}))
	payload := j.NewObject(j.M("messages", j.NewArray(j.NewObject(j.M("role", "system"), j.M("content", lazy)))))
	re := regexp.MustCompile(`^\[cache-bust:[0-9a-f-]{36}\]\noriginal$`)
	seen := ""
	for i := 0; i < 2; i++ {
		out := PrefixCacheBreak(payload, opts, core.OpenAIChatCompletions)
		messages, _ := out.Array("messages")
		content, ok := messages.At(0).(*j.Object).Field("content").(j.LazyText)
		if !ok {
			t.Fatal("lazy lost")
		}
		chunks := content.Chunks()
		if len(chunks) != 2 || !re.MatchString(chunks[0].Text) || chunks[0].Text == seen || chunks[1].Blob == nil || chunks[1].Blob.FileKey != "synthetic" {
			t.Fatal("marker/blob invalid")
		}
		seen = chunks[0].Text
	}
}
