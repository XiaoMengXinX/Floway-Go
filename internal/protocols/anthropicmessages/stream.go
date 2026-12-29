package anthropicmessages

import (
	"context"
	"errors"
	"iter"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// DecodeStream decodes the events of an upstream response and stops reading
// after message_stop or error. A stream that ends without either is not an error
// here. onSSEFrame, which may be nil, and the handling of ctx are described at
// [common.DecodeTargetStreamFrames].
func DecodeStream(ctx context.Context, frames iter.Seq2[common.SSEFrame, error], onSSEFrame func(common.SSEFrame) error) iter.Seq2[*jsonx.Object, error] {
	return func(yield func(*jsonx.Object, error) bool) {
		decoded := common.DecodeTargetStreamFrames(ctx, frames, common.TargetStreamOptions{
			Protocol:               "Anthropic Messages",
			MalformedJSONEventName: "message",
			OnSSEFrame:             onSSEFrame,
		})
		for frame, err := range decoded {
			if err != nil {
				yield(nil, err)
				return
			}
			if frame.Done || !yield(frame.Data, nil) || isTerminalEvent(frame.Data) {
				return
			}
		}
	}
}

func isTerminalEvent(event *jsonx.Object) bool {
	kind, _ := event.String("type")
	return kind == "message_stop" || kind == "error"
}

// MissingTerminalMessage is the error of a stream that was cut off.
const MissingTerminalMessage = "Anthropic Messages stream ended without a message_stop event."

// CollectResult reassembles a stream up to its message_stop event, without which
// it fails even if the message seems complete. An error event is returned as a
// [*common.EventError].
func CollectResult(frames iter.Seq2[common.ProtocolFrame[*jsonx.Object], error]) (*jsonx.Object, error) {
	accumulator := NewEventAccumulator()
	for frame, err := range frames {
		if err != nil {
			return nil, err
		}
		if frame.Done {
			continue
		}
		if err := accumulator.Accept(frame.Event); err != nil {
			return nil, err
		}
		if isTerminalEvent(frame.Event) {
			return accumulator.Result()
		}
	}
	return nil, errors.New(MissingTerminalMessage)
}

// FrameToSSE encodes a frame for a client. There is none for the end marker.
func FrameToSSE(frame common.ProtocolFrame[*jsonx.Object]) (sse common.SSEFrame, ok bool) {
	if frame.Done {
		return common.SSEFrame{}, false
	}
	return common.NewNamedSSEFrame(common.JSONText(frame.Event), frame.Event.Field("type")), true
}
