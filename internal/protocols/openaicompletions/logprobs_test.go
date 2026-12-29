package openaicompletions

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestLogprobsAppendToOwnedArray(t *testing.T) {
	tokens := jsonx.NewArray("a")
	fragment := jsonx.NewObject(jsonx.M("tokens", tokens))
	first := accumulateLogprobs(jsonx.Undefined, fragment).(*jsonx.Object)
	owned, _ := first.Array("tokens")
	next := accumulateLogprobs(first, fragment).(*jsonx.Object)
	if next.Field("tokens") != owned || owned.Len() != 2 || tokens.Len() != 1 {
		t.Fatal("expected in-place append to a private copy")
	}
}

func TestUndefinedCompletionFields(t *testing.T) {
	first := jsonx.NewObject(jsonx.M("index", jsonx.Int(0)), jsonx.M("text", "a"), jsonx.M("logprobs", jsonx.NewObject(jsonx.M("tokens", jsonx.NewArray("a")))))
	second := jsonx.NewObject(jsonx.M("index", jsonx.Int(0)))
	second.Define("text", jsonx.Undefined)
	second.Define("logprobs", jsonx.Undefined)
	r, err := Reassemble(func(yield func(*jsonx.Object, error) bool) {
		for _, c := range []*jsonx.Object{first, second} {
			chunk := jsonx.NewObject(jsonx.M("choices", jsonx.NewArray(c)))
			if c == first {
				chunk.Set("service_tier", "default")
			} else {
				chunk.Define("service_tier", jsonx.Undefined)
			}
			if !yield(chunk, nil) {
				return
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	choices, _ := r.Array("choices")
	c := choices.At(0).(*jsonx.Object)
	if r.Field("service_tier") != "default" || c.Field("text") != "a" || !c.Has("logprobs") {
		t.Fatal(c)
	}
}
