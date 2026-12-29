package openaichatcompletions

import (
	"context"
	"errors"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
)

func TestEarlyStop(t *testing.T) {
	t.Parallel()
	t.Run("reader", func(t *testing.T) {
		t.Parallel()
		started, closed := false, false
		records := ReadEvents(func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
			started = true
			defer func() { closed = true }()
			event := jsonx.NewObject(jsonx.M("model", "m"), jsonx.M("choices", jsonx.NewArray()))
			if yield(common.EventFrame(event), nil) {
				t.Fatal("pulled after cancellation")
			}
		}, newTrace(), ReadOptions{})
		if started {
			t.Fatal("eager read")
		}
		for _, err := range records {
			if err != nil {
				t.Fatal(err)
			}
			break
		}
		if !closed {
			t.Fatal("upstream iterator still open")
		}
	})
	t.Run("writer", func(t *testing.T) {
		t.Parallel()
		started, closed := false, false
		turns := newTrace()
		frames := WriteEvents(func(yield func(ir.Record, error) bool) {
			started = true
			defer func() { closed = true }()
			for _, record := range []ir.Record{
				ir.Write{Kind: ir.Assign, Path: ir.Path{"model"}, Value: "m"},
				ir.Start{},
				ir.Write{Kind: ir.Initialize, Path: ir.ChoicePath(0), Value: jsonx.NewObject(jsonx.M("items", jsonx.NewArray()))},
				ir.Write{Kind: ir.Assign, Path: ir.Path{"choices", 0, "refusal_details"}, Value: jsonx.NewObject(
					jsonx.M("category", nil),
					jsonx.M("explanation", "why"),
				)},
				ir.ChoiceEnd{Choice: 0, FinishReason: ir.FinishContentFilter},
			} {
				if !yield(record, nil) {
					return
				}
			}
			t.Fatal("pulled past choice_end")
		}, turns, vectorOptions())
		if started {
			t.Fatal("eager read")
		}
		count := 0
		for _, err := range frames {
			if err != nil {
				t.Fatal(err)
			}
			count++
			if count == 2 {
				break
			}
		}
		if !closed || turns.calls.Len() != 0 {
			t.Fatal("writer continued to encode a sidecar after cancellation")
		}
	})
}

func TestUpstreamCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancelCause(t.Context())
	cause := errors.New("client disconnected")
	frames := func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
		if !yield(common.EventFrame(jsonx.NewObject(jsonx.M("model", "m"), jsonx.M("choices", jsonx.NewArray()))), nil) {
			return
		}
		cancel(cause)
		yield(common.ProtocolFrame[*jsonx.Object]{}, context.Cause(ctx))
	}
	turns := newTrace()
	for _, err := range WriteEvents(ReadEvents(frames, turns, ReadOptions{}), turns, vectorOptions()) {
		if err != cause {
			t.Fatalf("got %v, want original cancellation cause", err)
		}
		return
	}
	t.Fatal("cancellation did not reach the writer")
}

func TestConcurrentChoiceStreams(t *testing.T) {
	request, err := Target.Write(ir.Header{Settings: jsonx.NewObject(jsonx.M("stream", true))}, nil, composition.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"first", "second"} {
		t.Run(text, func(t *testing.T) {
			t.Parallel()
			turns := newTrace()
			choice := jsonx.NewObject(
				jsonx.M("index", jsonx.Int(0)),
				jsonx.M("delta", jsonx.NewObject(jsonx.M("content", text))),
				jsonx.M("finish_reason", "stop"),
			)
			frames := func(yield func(common.ProtocolFrame[*jsonx.Object], error) bool) {
				yield(common.EventFrame(jsonx.NewObject(jsonx.M("model", "m"), jsonx.M("choices", jsonx.NewArray(choice)))), nil)
			}
			for _, err := range request.ReadEvents(frames, turns) {
				if err != nil {
					t.Fatal(err)
				}
			}
			if turns.calls.Len() != 1 || object(object(turns.calls.At(0)).Field("turn")).Field("content") != text {
				t.Fatal("native turn from another stream")
			}
			if fragments := turns.builder.Fragments(); len(fragments) != 1 || fragments[0] != text {
				t.Fatalf("unexpected fragments %q", fragments)
			}
		})
	}
}
