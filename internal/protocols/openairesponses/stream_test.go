package openairesponses_test

import (
	"context"
	"errors"
	"iter"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
)

func parse(t *testing.T, text string) *jsonx.Object {
	t.Helper()
	value, err := jsonx.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return value.(*jsonx.Object)
}

// sseSource yields the texts as frames. It fails the test if it is asked for
// more, and reports whether it was closed by the consumer.
func sseSource(t *testing.T, texts ...string) (frames iter.Seq2[common.SSEFrame, error], closed *bool) {
	closed = new(bool)
	return func(yield func(common.SSEFrame, error) bool) {
		for _, text := range texts {
			if !yield(common.NewSSEFrame(text), nil) {
				*closed = true
				return
			}
		}
		t.Error("read past the last frame")
	}, closed
}

const createdEvent = `{"type":"response.created","response":{"id":"r","status":"in_progress","output":[]}}`

func TestExpandingMessageOfUser(t *testing.T) {
	t.Parallel()
	const (
		userMessage = `{"type":"message","id":"um","role":"user","content":[{"type":"input_text","text":"kept"}]}`
		completed   = `{"type":"response.completed","response":{"id":"r","status":"completed","output":[` + userMessage + `,{"type":"compaction","id":"cp"}]}}`
		message     = "Cannot read properties of undefined (reading 'length')"
	)

	t.Run("without its own events", func(t *testing.T) {
		t.Parallel()
		frames, closed := sseSource(t, createdEvent, completed)
		var events []*jsonx.Object
		var failure error
		for event, err := range openairesponses.DecodeStream(t.Context(), frames) {
			if failure = err; err == nil {
				events = append(events, event)
			}
		}
		var parseError *common.StreamError
		if !errors.As(failure, &parseError) || parseError.Kind != common.StreamParse ||
			parseError.Message != message || parseError.Raw != completed {
			t.Fatalf("got error %#v", failure)
		}
		var typeError *jsonx.TypeError
		if !errors.As(parseError.Cause, &typeError) || typeError.Message != message {
			t.Errorf("got cause %#v", parseError.Cause)
		}
		if len(events) != 1 || !*closed {
			t.Errorf("got %d events, source closed: %v", len(events), *closed)
		}
	})

	t.Run("with its own events", func(t *testing.T) {
		t.Parallel()
		frames, _ := sseSource(t, createdEvent, `{"type":"response.output_item.done","output_index":0,"item":`+userMessage+`}`, completed)
		count := 0
		for _, err := range openairesponses.DecodeStream(t.Context(), frames) {
			if err != nil {
				t.Fatal(err)
			}
			count++
		}
		if count != 3 {
			t.Errorf("got %d events", count)
		}
	})
}

func TestDecodeStreamStopsWithConsumer(t *testing.T) {
	t.Parallel()
	for name, texts := range map[string][]string{
		"structured": {`{"type":"response.output_item.added","output_index":0}`},
		"expansion":  {`{"type":"response.completed","response":{"id":"r","status":"completed","output":[]}}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			frames, closed := sseSource(t, texts...)
			for _, err := range openairesponses.DecodeStream(t.Context(), frames) {
				if err != nil {
					t.Fatal(err)
				}
				break
			}
			if !*closed {
				t.Error("source was not closed")
			}
		})
	}
}

func TestNormalizeStreamIgnoresCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	source := func(yield func(openairesponses.ParsedEvent, error) bool) {
		yield(openairesponses.ParsedEvent{Event: parse(t, createdEvent)}, nil)
	}
	count := 0
	for _, err := range openairesponses.NormalizeStream(ctx, source) {
		if err != nil {
			t.Fatal(err)
		}
		count++
	}
	if count != 1 {
		t.Errorf("got %d events", count)
	}
}
