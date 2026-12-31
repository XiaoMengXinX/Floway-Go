package openaichatcompletions

import (
	"slices"
	"testing"
	"testing/synctest"

	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type orderedWrap struct {
	started chan string
	release map[string]chan struct{}
}

func (w orderedWrap) Wrap(value *string, _ chat.AffinityIdentity, domain string, _ chat.AffinityWrapOptions) (string, error) {
	w.started <- domain
	if *value == "first" {
		<-w.release[domain]
	}
	return "wrapped-" + *value, nil
}

func TestChoiceWrappingOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		codec := orderedWrap{make(chan string, 5), map[string]chan struct{}{detailDomain: make(chan struct{}), opaqueDomain: make(chan struct{})}}
		stream := egressStream{options: chat.AffinityEgressOptions{Codec: codec}, choices: make(map[int64]*choiceState)}
		choice := func(index int64, value string) *j.Object {
			detail := fields("type", "reasoning.encrypted", "data", value)
			details := j.NewArray(detail)
			if index == 4 {
				details.Append(fields("type", "reasoning.encrypted", "data", "other"))
			}
			delta := fields("reasoning_details", details, "reasoning_opaque", value)
			return fields("index", j.Int(index), "delta", delta, "finish_reason", "stop")
		}
		event := fields("choices", j.NewArray(choice(4, "first"), choice(2, "second")))
		var frames []*j.Object
		done := make(chan error, 1)
		go func() {
			done <- stream.emit(event, func(item p.Result[*j.Object]) { frames = append(frames, item.Value) })
		}()
		for i, domain := range []string{detailDomain, opaqueDomain} {
			synctest.Wait()
			if i == 1 && <-codec.started != detailDomain {
				t.Fatal("expected second choice detail before carriers")
			}
			if len(codec.started) != 2 || len(frames) != i {
				t.Errorf("blocked %s: started %d, emitted %d frames", domain, len(codec.started), len(frames))
			}
			for len(codec.started) > 0 {
				if got := <-codec.started; got != domain {
					t.Errorf("wrap domain %q, want %q", got, domain)
				}
			}
			close(codec.release[domain])
		}
		check(t, <-done)
		if len(frames) != 3 {
			t.Fatalf("got %d frames", len(frames))
		}
		for i, expected := range []string{"wrapped-first", "wrapped-second"} {
			visible := child(object(array(frames[0], "choices").At(i)), "delta")
			carrier := child(object(array(frames[1], "choices").At(i)), "delta")
			if visible.Has("reasoning_opaque") || object(array(visible, "reasoning_details").At(0)).Field("data") != expected || carrier.Field("reasoning_opaque") != expected {
				t.Errorf("choice %d: expected %q in both wrapped frames", i, expected)
			}
		}
	})
}

func TestAffinityProjectionIsolation(t *testing.T) {
	codec, err := chat.NewAffinityCodec(serverSecret)
	check(t, err)
	m := model(fields("id", "m"))
	source := chat.NewAffinityIdentity(&shared.UpstreamSnapshot{ID: "a"}, m, nil)
	other := chat.TargetCompatibilityIdentity(&shared.UpstreamSnapshot{ID: "b"}, m)
	wrap := func(domain, value string) string {
		blob, err := codec.Wrap(&value, source, domain, chat.AffinityWrapOptions{})
		check(t, err)
		return blob
	}
	opaque, detail := wrap(opaqueDomain, "opaque"), wrap(detailDomain, "detail")
	original := fields("type", "reasoning.encrypted", "data", detail)
	assistant := fields("role", "assistant", "reasoning_opaque", opaque, "reasoning_details", j.NewArray(original))
	user := fields("role", "user", "content", "u")
	payload := fields("messages", j.NewArray(user, assistant))
	unwrapped, err := UnwrapAffinity(payload, codec)
	check(t, err)
	degraded, err := ProjectAffinityIngress(unwrapped.Payload, other)
	check(t, err)
	if object(array(degraded, "messages").At(1)).Len() != 1 {
		t.Fatal("incompatible reasoning survived projection")
	}
	restored, err := ProjectAffinityIngress(unwrapped.Payload, source.Compatibility)
	check(t, err)
	messages := array(restored, "messages")
	projected := object(messages.At(1))
	if messages.At(0) != user || projected.Field("reasoning_opaque") != "opaque" || object(array(projected, "reasoning_details").At(0)).Field("data") != "detail" {
		t.Fatal("projection changed an unrelated message or lost original reasoning")
	}
	if assistant.Field("reasoning_opaque") != opaque || original.Field("data") != detail || hasAssistantAffinityAnnotation(assistant) {
		t.Fatal("input mutated")
	}
	again, err := ProjectAffinityIngress(restored, other)
	check(t, err)
	if again != restored {
		t.Fatal("projection retained affinity annotations")
	}
}

func TestRepeatedIndexFinishesAfterChunk(t *testing.T) {
	codec := orderedWrap{started: make(chan string, 1)}
	stream := egressStream{options: chat.AffinityEgressOptions{Codec: codec}, choices: make(map[int64]*choiceState)}
	choice := func(value string, finish any) *j.Object {
		return fields("index", j.Int(0), "delta", fields("reasoning_opaque", value), "finish_reason", finish)
	}
	var output []*j.Object
	check(t, stream.emit(fields("choices", j.NewArray(choice("A", "stop"), choice("B", nil))), func(r p.Result[*j.Object]) { output = append(output, object(array(r.Value, "choices").At(0))) }))
	if len(output) != 2 || child(output[0], "delta").Field("reasoning_opaque") != "wrapped-B" || output[1].Field("finish_reason") != "stop" || !stream.choices[0].closed {
		t.Fatal(output)
	}
}

func TestProjectionIgnoresTextDetailSlot(t *testing.T) {
	d := chat.WithOpaqueBlobAffinity(fields("type", "text", "data", "x"), chat.OpaqueBlobAffinitySlots{"data": {}})
	payload := fields("messages", j.NewArray(fields("role", "assistant", "reasoning_details", j.NewArray(d))))
	var target shared.OpaqueBlobIdentity
	got, err := ProjectAffinityIngress(payload, target)
	if err != nil || got != payload {
		t.Fatal(got, err)
	}
}

func TestRepeatedTerminalChoices(t *testing.T) {
	stream := egressStream{options: chat.AffinityEgressOptions{Codec: orderedWrap{started: make(chan string, 2)}}, choices: make(map[int64]*choiceState)}
	choice := func(value, reason string) *j.Object {
		return fields("index", j.Int(0), "delta", fields("reasoning_opaque", value), "finish_reason", reason)
	}
	var chunks []*j.Array
	check(t, stream.emit(fields("choices", j.NewArray(choice("A", "stop"), choice("B", "length"))), func(r p.Result[*j.Object]) { chunks = append(chunks, array(r.Value, "choices")) }))
	if len(chunks) != 2 || chunks[0].Len() != 2 || chunks[1].Len() != 2 {
		t.Fatal(chunks)
	}
	for i, reason := range []string{"stop", "length"} {
		if child(object(chunks[0].At(i)), "delta").Field("reasoning_opaque") != "wrapped-B" || object(chunks[1].At(i)).Field("finish_reason") != reason {
			t.Fatal(chunks)
		}
	}
}

func TestThinkingBlockAffinityRoundTrip(t *testing.T) {
	codec, err := chat.NewAffinityCodec(serverSecret)
	check(t, err)
	m := model(fields("id", "m"))
	source := chat.NewAffinityIdentity(&shared.UpstreamSnapshot{ID: "a"}, m, nil)
	other := chat.TargetCompatibilityIdentity(&shared.UpstreamSnapshot{ID: "b"}, m)
	raw := "native redacted payload"
	redacted := fields("type", "redacted_thinking", "data", raw)
	thinking := fields("type", "thinking", "thinking", "visible")
	stream := egressStream{options: chat.AffinityEgressOptions{Codec: codec, Affinity: source}, mode: "thinking_blocks", choices: make(map[int64]*choiceState)}
	var frames []*j.Object
	event := fields("choices", j.NewArray(fields("index", j.Int(0), "delta", fields("thinking_blocks", j.NewArray(redacted, thinking)), "finish_reason", "stop")))
	check(t, stream.emit(event, func(item p.Result[*j.Object]) { frames = append(frames, item.Value) }))
	if len(frames) != 1 {
		t.Fatalf("thinking blocks must not synthesize opaque: %d", len(frames))
	}
	choice := object(array(frames[0], "choices").At(0))
	delta := child(choice, "delta")
	wrapped := object(array(delta, "thinking_blocks").At(0)).Field("data")
	if wrapped == raw || choice.Field("finish_reason") != "stop" || delta.Has("reasoning_opaque") || redacted.Field("data") != raw {
		t.Fatal("incorrect wrapped projection")
	}
	// A valid token cannot confer owned affinity in another carrier or
	// under another API key's derived secret.
	wrappedText, ok := wrapped.(string)
	if !ok {
		t.Fatal("missing wrapped text")
	}
	wrongDomain, err := codec.Unwrap(wrappedText, detailDomain)
	check(t, err)
	otherCodec, err := chat.NewAffinityCodec("cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd")
	check(t, err)
	wrongKey, err := otherCodec.Unwrap(wrappedText, thinkingDomain)
	check(t, err)
	for _, foreign := range []chat.DecodedAffinityBlob{wrongDomain, wrongKey} {
		if foreign.Kind != "foreign" || foreign.Value == nil || *foreign.Value != wrappedText {
			t.Fatal("carrier or key scope accepted foreign affinity")
		}
	}
	assistant := fields("role", "assistant", "thinking_blocks", delta.Field("thinking_blocks"), "reasoning_content", "visible")
	payload := fields("messages", j.NewArray(assistant))
	unwrapped, err := UnwrapAffinity(payload, codec)
	check(t, err)
	same, err := ProjectAffinityIngress(unwrapped.Payload, source.Compatibility)
	check(t, err)
	result := object(array(same, "messages").At(0))
	if object(array(result, "thinking_blocks").At(0)).Field("data") != raw || array(result, "thinking_blocks").At(1) != thinking {
		t.Fatal("owned thinking block did not round trip")
	}
	degraded, err := ProjectAffinityIngress(unwrapped.Payload, other)
	check(t, err)
	result = object(array(degraded, "messages").At(0))
	if result.Has("thinking_blocks") || result.Has("reasoning_content") {
		t.Fatal("incompatible provider reasoning leaked")
	}
	if object(array(assistant, "thinking_blocks").At(0)).Field("data") != wrapped {
		t.Fatal("input modified")
	}
}
func TestDisabledSidecarDoesNotExposeRawNativeBlobs(t *testing.T) {
	visible := fields("type", "thinking", "thinking", "visible")
	malformed := fields("type", "redacted_thinking", "data", j.NewObject(j.M("raw", "provider blob")))
	delta := fields("reasoning_opaque", "provider opaque", "reasoning_details", j.NewArray(fields("type", "reasoning.encrypted", "data", "provider ciphertext")), "thinking_blocks", j.NewArray(fields("type", "redacted_thinking", "data", "provider secret"), malformed, visible), "reasoning_content", "reason")
	first := fields("finish_reason", "stop", "delta", delta, "index", j.Int(0), "custom", "keep")
	empty := fields("index", j.Int(1), "delta", fields("reasoning_details", fields("type", "reasoning.encrypted", "data", j.Int(42))), "finish_reason", nil)
	unchanged := fields("index", j.Int(2), "delta", j.NewObject(), "finish_reason", nil)
	event := fields("usage", fields("custom", 1), "choices", j.NewArray(first, empty, unchanged), "unexpected", true)
	scrubbed := scrubDisabledSidecarEvent(event)
	choices := array(scrubbed, "choices")
	choice := object(choices.At(0))
	out := child(choice, "delta")
	if out.Has("reasoning_opaque") || out.Has("reasoning_details") || array(out, "thinking_blocks").Len() != 1 || array(out, "thinking_blocks").At(0) != visible || choice.Field("finish_reason") != "stop" || choice.Field("custom") != "keep" || out.Field("reasoning_content") != "reason" {
		t.Fatal("disabled sidecar emitted protected material or omitted unprotected fields")
	}
	if child(object(choices.At(1)), "delta").Has("reasoning_details") || choices.At(2) != unchanged || scrubbed.Field("usage") != event.Field("usage") || scrubbed.Field("unexpected") != true || !slices.Equal(scrubbed.Keys(), event.Keys()) || !slices.Equal(choice.Keys(), first.Keys()) {
		t.Fatal("disabled mode changed unrelated event shape")
	}
	if !delta.Has("reasoning_opaque") || array(delta, "thinking_blocks").Len() != 3 || scrubDisabledSidecarEvent(fields("choices", j.NewArray(unchanged))).Field("choices") == nil {
		t.Fatal("source mutated")
	}
	untouched := fields("choices", j.NewArray(unchanged), "extra", true)
	if scrubDisabledSidecarEvent(untouched) != untouched {
		t.Fatal("unaffected frame copied or removed")
	}
}
