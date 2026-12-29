package openairesponses

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

type frame = common.ProtocolFrame[*jsonx.Object]

func TestConsumerStops(t *testing.T) {
	t.Parallel()
	t.Run("reader", func(t *testing.T) {
		t.Parallel()
		started, closed := false, false
		frames := func(yield func(frame, error) bool) {
			started = true
			defer func() { closed = true }()
			response := jsonx.NewObject(jsonx.M("id", "resp_1"), jsonx.M("model", "m"))
			if yield(common.EventFrame(jsonx.NewObject(jsonx.M("type", "response.created"), jsonx.M("response", response))), nil) {
				t.Fatal("reader asked for another envelope")
			}
		}
		stream := ReadEvents(frames, nil)
		if started {
			t.Fatal("read started before iteration")
		}
		for record, err := range stream {
			if err != nil {
				t.Fatal(err)
			}
			if record.(ir.Write).Value != "m" {
				t.Fatalf("unexpected first record: %v", record)
			}
			break
		}
		if !closed {
			t.Fatal("frames still open")
		}
	})
	t.Run("writer", func(t *testing.T) {
		t.Parallel()
		pulls, ids := 0, 0
		closed := false
		opts := fixedOptions()
		opts.ResponseID = func() string { ids++; return "resp_test" }
		records := func(yield func(ir.Record, error) bool) {
			defer func() { closed = true }()
			for _, record := range []ir.Record{ir.Write{Kind: ir.Assign, Path: ir.Path{"model"}, Value: "m"}, ir.Start{}, ir.Ping{}} {
				pulls++
				if !yield(record, nil) {
					return
				}
			}
		}
		tools := jsonx.NewArray(jsonx.NewObject(jsonx.M("type", "function"), jsonx.M("name", "fn")))
		choice := jsonx.NewObject(jsonx.M("type", "function"), jsonx.M("name", "fn"))
		p := jsonx.NewObject(jsonx.M("tools", tools), jsonx.M("tool_choice", choice))
		frames := source{opts}.WriteEvents(p, records, nil, composition.Options{})
		if pulls != 0 || ids != 1 {
			t.Fatalf("before iteration: pulls %d IDs %d", pulls, ids)
		}
		for f, err := range frames {
			if err != nil {
				t.Fatal(err)
			}
			response, _ := f.Event.Object("response")
			echoed, ok := response.Array("tools")
			if response.Field("id") != "resp_test" || !ok || echoed == tools || echoed.Len() != 1 || echoed.At(0) != tools.At(0) || response.Field("tool_choice") != choice {
				t.Fatal("response ID or echo identity changed")
			}
			break
		}
		if pulls != 2 || !closed {
			t.Fatalf("pulls %d closed %v", pulls, closed)
		}
	})
}

func TestCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancelCause(t.Context())
	reason := errors.New("upstream stopped")
	frames := func(yield func(frame, error) bool) {
		cancel(reason)
		if yield(frame{}, context.Cause(ctx)) {
			t.Fatal("continued past cancellation")
		}
	}
	records := ReadEvents(frames, nil)
	var got error
	for _, err := range Source.WriteEvents(jsonx.NewObject(), records, nil, composition.Options{}) {
		if err == nil {
			t.Fatal("unexpected event after cancellation")
		}
		got = err
	}
	if got != reason {
		t.Fatalf("got %v, want cancellation cause", got)
	}
}

func TestConcurrentReadEvents(t *testing.T) {
	request, err := Target.Write(ir.Header{Settings: jsonx.NewObject(jsonx.M("stream", true))}, nil, composition.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"first", "second"} {
		t.Run(text, func(t *testing.T) {
			t.Parallel()
			part := jsonx.NewObject(jsonx.M("type", "output_text"), jsonx.M("text", text))
			message := jsonx.NewObject(jsonx.M("type", "message"), jsonx.M("id", "msg"), jsonx.M("content", jsonx.NewArray(part)))
			response := jsonx.NewObject(jsonx.M("id", "resp"), jsonx.M("model", text), jsonx.M("output", jsonx.NewArray(message)))
			turns := &turnLog{roundtrip.NewReferenceBuilder(), jsonx.NewArray()}
			stream := request.ReadEvents(func(yield func(frame, error) bool) {
				if yield(common.EventFrame(jsonx.NewObject(jsonx.M("type", "response.completed"), jsonx.M("response", response))), nil) {
					t.Fatal("continued past terminal")
				}
			}, turns)
			var last ir.Record
			for record, err := range stream {
				if err != nil {
					t.Fatal(err)
				}
				last = record
			}
			if last != (ir.Finish{Status: ir.Completed}) || turns.calls.Len() != 1 {
				t.Fatalf("last record %v, turns %d", last, turns.calls.Len())
			}
			if got := turns.refs.Fragments(); len(got) != 1 || got[0] != text {
				t.Fatalf("unexpected fragments %q", got)
			}
		})
	}
}

func TestSelectorExtension(t *testing.T) {
	t.Parallel()
	for _, value := range []any{nil, false, ""} {
		t.Run(fmt.Sprint(value), func(t *testing.T) {
			t.Parallel()
			selector := jsonx.NewObject(jsonx.M("type", "function"), jsonx.M("name", "a"), jsonx.M("extra", value))
			_, err := RequireCallableSelector(selector)
			if _, ok := errors.AsType[*shared.InputError](err); !ok {
				t.Fatalf("expected input error for extension, got %v", err)
			}
		})
	}
}
