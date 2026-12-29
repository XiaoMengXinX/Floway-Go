package openairesponses

import (
	"context"
	"iter"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
)

// ParsedEvent is an event together with the text it was parsed from.
type ParsedEvent struct {
	Event *jsonx.Object
	Raw   string
}

// DecodeStream decodes and normalizes the events of an upstream response, as
// [NormalizeStream] describes. It also stops at [DONE]. The handling of ctx is
// described at [common.DecodeTargetStreamFrames].
func DecodeStream(ctx context.Context, frames iter.Seq2[common.SSEFrame, error]) iter.Seq2[*jsonx.Object, error] {
	return NormalizeStream(ctx, parseSSE(ctx, frames))
}

func parseSSE(ctx context.Context, frames iter.Seq2[common.SSEFrame, error]) iter.Seq2[ParsedEvent, error] {
	return func(yield func(ParsedEvent, error) bool) {
		decoded := common.DecodeTargetStreamFrames(ctx, frames, common.TargetStreamOptions{
			Protocol:               "OpenAI Responses",
			MalformedJSONEventName: "response",
		})
		for frame, err := range decoded {
			if err != nil {
				yield(ParsedEvent{}, err)
				return
			}
			if frame.Done || !yield(ParsedEvent{withEventName(frame.Data, frame.Frame.Event), frame.Frame.Data}, nil) {
				return
			}
		}
	}
}

// withEventName takes the type of an event that has none from its SSE event name.
func withEventName(event *jsonx.Object, name jsonx.Value) *jsonx.Object {
	if !jsvalue.Truthy(name) || jsvalue.Truthy(event.Field("type")) {
		return event
	}
	event = event.ShallowCopy()
	event.Set("type", name)
	return event
}

// NormalizeStream turns what upstreams send into a complete stream: events have
// a sequence number, and a final response that no output events preceded is
// expanded to the events that describe it. Pings are removed, and reading stops
// after a terminal event. A stream that ends without one is not an error here.
//
// Errors of events are passed on. A response that cannot be expanded is a parse
// error, or an abort if ctx is cancelled; ctx has no other effect.
func NormalizeStream(ctx context.Context, events iter.Seq2[ParsedEvent, error]) iter.Seq2[*jsonx.Object, error] {
	return func(yield func(*jsonx.Object, error) bool) {
		var sequence sequencer
		structured := false // whether events have described the output
		sent := map[string]bool{}
		for parsed, err := range events {
			if err != nil {
				yield(nil, err)
				return
			}
			event := parsed.Event
			kind, _ := event.String("type")
			if kind == "ping" {
				continue
			}
			terminal := IsTerminalEvent(event)
			if response, ok := event.Get("response"); ok && terminal && !structured {
				expanded, err := expand(response, ExpandOptions{})
				if err != nil {
					yield(nil, expansionError(ctx, err, parsed.Raw))
					return
				}
				for _, event := range expanded {
					if kind, _ := event.String("type"); !sent[kind] && !yield(sequence.stampNext(event), nil) {
						return
					}
				}
				return
			}
			structured = structured || isStructuredEvent(event)
			if !structured && !terminal && kind != "error" {
				sent[kind] = true
			}
			if !yield(sequence.stamp(event), nil) || terminal {
				return
			}
		}
	}
}

func expansionError(ctx context.Context, err error, raw string) error {
	if ctx.Err() != nil {
		return common.AbortedStreamError(ctx)
	}
	return &common.StreamError{Kind: common.StreamParse, Message: err.Error(), Raw: raw, Cause: err}
}

// isStructuredEvent reports whether event is about more than the response as a
// whole. Unknown events are assumed to be.
func isStructuredEvent(event *jsonx.Object) bool {
	switch kind, _ := event.String("type"); kind {
	case "response.queued", "response.created", "response.in_progress", "error":
		return false
	}
	return !IsTerminalEvent(event)
}

// sequencer assigns sequence numbers. The zero value starts at 0.
type sequencer struct{ next float64 }

// stampNext returns a copy of event with the next number.
func (s *sequencer) stampNext(event *jsonx.Object) *jsonx.Object {
	event = event.ShallowCopy()
	event.Set("sequence_number", jsonx.Float(s.next))
	s.next++
	return event
}

// stamp keeps an existing number and continues from it unless that would go back.
func (s *sequencer) stamp(event *jsonx.Object) *jsonx.Object {
	number := event.Field("sequence_number")
	if number == jsonx.Undefined {
		return s.stampNext(event)
	}
	if number, ok := jsonx.ReadSafeInteger(number); ok && float64(number) >= s.next {
		s.next = float64(number) + 1
	}
	return event
}
