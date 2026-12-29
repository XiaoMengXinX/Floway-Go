package openaichatcompletions

import (
	"context"
	"iter"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaicommon"
)

// IsErrorEvent reports whether a stream event describes an error.
func IsErrorEvent(event jsonx.Value) bool {
	_, ok := common.OpenAIErrorPayloadMessage(event)
	return ok
}

// IsTerminalFinishReason reports whether reason, a finish_reason, says that the
// choice has finished. Some relays send an empty text while it has not.
func IsTerminalFinishReason(reason jsonx.Value) bool {
	text, _ := reason.(string)
	return text != ""
}

// DecodeStream decodes the events of an upstream response and stops reading
// after an error or [DONE]. Without either, the stream is incomplete unless
// expectedChoices choices have finished; this is n in the request, which is 1 by
// default. The handling of ctx is described at [common.DecodeTargetStreamFrames].
func DecodeStream(ctx context.Context, frames iter.Seq2[common.SSEFrame, error], expectedChoices int) iter.Seq2[*jsonx.Object, error] {
	return func(yield func(*jsonx.Object, error) bool) {
		decoded := common.DecodeTargetStreamFrames(ctx, frames, common.TargetStreamOptions{Protocol: "OpenAI Chat Completions"})
		finished := map[int64]bool{}
		for frame, err := range decoded {
			if err != nil {
				yield(nil, err)
				return
			}
			if frame.Done {
				return
			}
			if IsErrorEvent(frame.Data) {
				yield(frame.Data, nil)
				return
			}
			choices, _ := frame.Data.Array("choices")
			for _, value := range choices.All() {
				choice, _ := value.(*jsonx.Object)
				if !IsTerminalFinishReason(choice.Field("finish_reason")) {
					continue
				}
				index, ok := jsonx.ReadSafeInteger(choice.Field("index"))
				if ok && index >= 0 && index < int64(expectedChoices) {
					finished[index] = true
				}
			}
			if !yield(frame.Data, nil) {
				return
			}
		}
		if len(finished) != expectedChoices {
			yield(nil, openaicommon.CutOffError(ctx, "OpenAI Chat Completions stream ended before all choices finished."))
		}
	}
}

// CollectResult reassembles a stream up to its end marker, which it may lack. An
// error event is returned as a [*common.EventError].
func CollectResult(frames iter.Seq2[common.ProtocolFrame[*jsonx.Object], error]) (*jsonx.Object, error) {
	return Reassemble(func(yield func(*jsonx.Object, error) bool) {
		for frame, err := range frames {
			if frame.Done || !yield(frame.Event, err) {
				return
			}
		}
	})
}

// FrameToSSE encodes a frame for a client. ok is false for an event that only
// reports usage if the client has not asked for it.
func FrameToSSE(frame common.ProtocolFrame[*jsonx.Object], includeUsageChunk bool) (sse common.SSEFrame, ok bool) {
	if !frame.Done && !includeUsageChunk && common.IsOpenAIUsageOnlyEventShape(frame.Event) {
		return common.SSEFrame{}, false
	}
	return openaicommon.UnnamedFrameToSSE(frame), true
}

// ToInputMessage converts the message of a response to the assistant message
// that replays it. Audio is only referred to by its ID.
func ToInputMessage(message *jsonx.Object) *jsonx.Object {
	audio, ok := message.Get("audio")
	message = message.ShallowCopy()
	if !ok {
		return message
	}
	message.Delete("audio")
	if audio != nil && audio != jsonx.Undefined {
		object, _ := audio.(*jsonx.Object)
		ref := jsonx.NewObject()
		ref.Define("id", object.Field("id"))
		audio = ref
	}
	message.Define("audio", audio)
	return message
}
