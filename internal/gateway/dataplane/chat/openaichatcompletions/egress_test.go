package openaichatcompletions

import (
	"slices"
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
)

func TestVisibleChunkOrderAndIdentity(t *testing.T) {
	delta := fields("content", "hello")
	choice := fields("finish_reason", nil, "delta", delta, "index", j.Int(0))
	second := fields("delta", fields("reasoning_opaque", nil), "index", j.Int(1))
	hidden := fields("index", j.Int(2), "delta", fields("reasoning_opaque", false))
	hidden.Define("finish_reason", j.Undefined)
	second.Define("logprobs", j.Undefined)
	extra := j.NewObject()
	event := fields("usage", extra, "choices", j.NewArray(choice, second, hidden), "model", "m", "created", j.Int(1), "object", "chat.completion.chunk", "id", "c")
	event.Define("custom", j.Undefined)
	stream := egressStream{choices: make(map[int64]*choiceState)}
	var got *j.Object
	check(t, stream.emit(event, func(r p.Result[*j.Object]) { got = r.Value }))
	if !slices.Equal(got.Keys(), []string{"id", "object", "created", "model", "choices", "usage", "custom"}) || got.Field("usage") != extra {
		t.Fatalf("chunk fields %v", got.Keys())
	}
	choices := array(got, "choices")
	if choices.Len() != 2 {
		t.Fatalf("got %d visible choices", choices.Len())
	}
	if keys := object(choices.At(1)).Keys(); !slices.Equal(keys, []string{"index", "logprobs", "delta", "finish_reason"}) {
		t.Fatalf("choice fields %v", keys)
	}
	if delta, ok := object(choices.At(1)).Object("delta"); !ok || delta.Len() != 0 {
		t.Fatalf("expected empty delta with logprobs, got %v", delta)
	}
	visible := object(choices.At(0))
	if got == event || visible == choice || child(visible, "delta") == delta || !slices.Equal(visible.Keys(), []string{"index", "delta", "finish_reason"}) {
		t.Fatalf("unexpected visible choice %v", visible.Keys())
	}
}

func BenchmarkEgressEmit128(b *testing.B) {
	choice := fields("index", j.Int(0), "delta", fields("content", "hello"), "finish_reason", nil)
	event := fields("id", "c", "object", "chat.completion.chunk", "created", j.Int(1), "model", "m", "choices", j.NewArray(choice))
	for _, name := range []string{"content", "extras"} {
		if name == "extras" {
			event.Set("system_fingerprint", "fp")
			choice.Set("logprobs", nil)
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				stream := egressStream{choices: make(map[int64]*choiceState)}
				for range 128 {
					if err := stream.emit(event, func(p.Result[*j.Object]) {}); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
