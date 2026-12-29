// Package openaicommon holds what the packages of the OpenAI protocols share
// beyond package common.
package openaicommon

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
)

// Envelope accumulates the members of Completions and Chat Completions chunks
// that describe the response as a whole. The zero value has seen no chunks.
type Envelope struct {
	id, model, created, usage jsonx.Value // nil until seen
}

// Accept applies a chunk. The first useful ID, model and creation time win, and
// the last usage.
func (e *Envelope) Accept(chunk *jsonx.Object) {
	if id := chunk.Field("id"); e.id == nil && jsvalue.Truthy(id) {
		e.id = id
	}
	if model := chunk.Field("model"); e.model == nil && jsvalue.Truthy(model) {
		e.model = model
	}
	created := chunk.Field("created")
	if seconds, ok := jsonx.ReadFinite(created); e.created == nil && ok && seconds != 0 {
		e.created = created
	}
	if usage := chunk.Field("usage"); jsvalue.Truthy(usage) {
		e.usage = usage
	}
}

// Result returns a new response with the given kind and choices.
func (e *Envelope) Result(kind string, choices *jsonx.Array) *jsonx.Object {
	return jsonx.NewObject(
		jsonx.M("id", orDefault(e.id, "")),
		jsonx.M("object", kind),
		jsonx.M("created", orDefault(e.created, jsonx.Int(0))),
		jsonx.M("model", orDefault(e.model, "")),
		jsonx.M("choices", choices),
	)
}

// Usage returns the usage, or Undefined if there was none.
func (e *Envelope) Usage() jsonx.Value { return orDefault(e.usage, jsonx.Undefined) }

func orDefault(value, fallback jsonx.Value) jsonx.Value {
	if value == nil {
		return fallback
	}
	return value
}

// CutOffError is the error for a stream that ended too early: an abort if ctx is
// cancelled, and otherwise an incomplete stream with the given message.
func CutOffError(ctx context.Context, message string) error {
	if ctx.Err() != nil {
		return common.AbortedStreamError(ctx)
	}
	return &common.StreamError{Kind: common.StreamIncomplete, Message: message}
}

// FrameToSSE encodes a frame, using the type of the event as its name.
func FrameToSSE(frame common.ProtocolFrame[*jsonx.Object]) common.SSEFrame {
	if frame.Done {
		return UnnamedFrameToSSE(frame)
	}
	return common.NewNamedSSEFrame(common.JSONText(frame.Event), frame.Event.Field("type"))
}

// UnnamedFrameToSSE is [FrameToSSE] without a name.
func UnnamedFrameToSSE(frame common.ProtocolFrame[*jsonx.Object]) common.SSEFrame {
	if frame.Done {
		return common.NewSSEFrame("[DONE]")
	}
	return common.NewSSEFrame(common.JSONText(frame.Event))
}
