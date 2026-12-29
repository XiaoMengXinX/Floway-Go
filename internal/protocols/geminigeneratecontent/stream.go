package geminigeneratecontent

import (
	"context"
	"errors"
	"iter"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// DecodeStream decodes the events of an upstream response and stops reading
// after an error, a blocked prompt or [DONE]. A finish reason does not end the
// stream, because usage and other candidates may follow. The handling of ctx is
// described at [common.DecodeTargetStreamFrames].
func DecodeStream(ctx context.Context, frames iter.Seq2[common.SSEFrame, error]) iter.Seq2[*jsonx.Object, error] {
	return func(yield func(*jsonx.Object, error) bool) {
		decoded := common.DecodeTargetStreamFrames(ctx, frames, common.TargetStreamOptions{
			Protocol:  "Gemini generateContent",
			RawFrames: true,
		})
		for frame, err := range decoded {
			if err != nil {
				yield(nil, err)
				return
			}
			if frame.Done || !yield(frame.Data, nil) || IsTerminalEvent(frame.Data) {
				return
			}
		}
	}
}

// IsPromptBlockReason reports whether reason, a blockReason, says that the
// prompt was blocked.
func IsPromptBlockReason(reason jsonx.Value) bool {
	text, ok := reason.(string)
	return ok && text != "" && text != "BLOCK_REASON_UNSPECIFIED" && text != "BLOCKED_REASON_UNSPECIFIED"
}

// IsTerminalEvent reports whether nothing follows event: it is an error or
// reports a blocked prompt.
func IsTerminalEvent(event *jsonx.Object) bool {
	feedback, _ := event.Object("promptFeedback")
	return IsErrorEvent(event) || IsPromptBlockReason(feedback.Field("blockReason"))
}

// CandidateCompletion tracks whether all candidates of a stream have finished.
// The zero value has seen no events.
type CandidateCompletion struct {
	finished map[int64]bool // by index, for every candidate seen
}

// Observe records the candidates of an event.
func (c *CandidateCompletion) Observe(event *jsonx.Object) error {
	return EachItem(event.Field("candidates"), func(item jsonx.Value) error {
		candidate, index, err := readCandidate(item)
		if err != nil {
			return err
		}
		if c.finished == nil {
			c.finished = map[int64]bool{}
		}
		c.finished[index] = c.finished[index] || IsTerminalFinishReason(candidate.Field("finishReason"))
		return nil
	})
}

// IsComplete reports whether there were candidates and all of them have finished.
func (c *CandidateCompletion) IsComplete() bool {
	for _, finished := range c.finished {
		if !finished {
			return false
		}
	}
	return len(c.finished) > 0
}

// MissingTerminalMessage is the error of a stream that was cut off.
const MissingTerminalMessage = "Gemini generateContent stream ended without a terminal event."

// CollectResult reassembles a stream. It fails unless all candidates finish or
// the prompt is blocked. An error event is returned as a [*common.EventError].
func CollectResult(frames iter.Seq2[common.ProtocolFrame[*jsonx.Object], error]) (*jsonx.Object, error) {
	accumulator := NewEventAccumulator()
	var completion CandidateCompletion
	for frame, err := range frames {
		if err != nil {
			return nil, err
		}
		if frame.Done {
			break
		}
		if err := accumulator.Accept(frame.Event); err != nil {
			return nil, err
		}
		if IsTerminalEvent(frame.Event) {
			return accumulator.Result(), nil
		}
		if err := completion.Observe(frame.Event); err != nil {
			return nil, err
		}
	}
	if !completion.IsComplete() {
		return nil, errors.New(MissingTerminalMessage)
	}
	return accumulator.Result(), nil
}

// FrameToSSE encodes a frame for a client. There is none for the end marker. An
// error is written as bare JSON, like the API does.
func FrameToSSE(frame common.ProtocolFrame[*jsonx.Object]) (sse common.SSEFrame, ok bool) {
	if frame.Done {
		return common.SSEFrame{}, false
	}
	data := common.JSONText(frame.Event)
	if IsErrorEvent(frame.Event) {
		return common.NewSSERawFrame(data), true
	}
	return common.NewSSEFrame(data), true
}
