// Package openaiimages implements the wire protocol of the OpenAI Images API:
// decoding, reassembling and encoding its event stream, and encoding requests to
// edit images.
//
// Payloads and events are *jsonx.Object values with the member names of the API.
package openaiimages

import (
	"context"
	"errors"
	"iter"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaicommon"
)

// StreamItem is an event with the frame that it came in.
type StreamItem = openaicommon.StreamItem

// IsPartialImageEvent reports whether event has a preview of the image.
func IsPartialImageEvent(event jsonx.Value) bool { return typeHasSuffix(event, ".partial_image") }

// IsCompletedEvent reports whether event has a finished image.
func IsCompletedEvent(event jsonx.Value) bool { return typeHasSuffix(event, ".completed") }

// typeHasSuffix disregards whether the image was generated or edited.
func typeHasSuffix(event jsonx.Value, suffix string) bool {
	object, _ := event.(*jsonx.Object)
	kind, _ := object.String("type")
	return strings.HasSuffix(kind, suffix)
}

// IsErrorEvent reports whether event describes an error.
func IsErrorEvent(event jsonx.Value) bool {
	object, _ := event.(*jsonx.Object)
	kind, _ := object.String("type")
	_, ok := common.OpenAIErrorPayloadMessage(event)
	return ok || kind == "error"
}

// DecodeStream decodes the events of an upstream response and stops reading
// after an error or a finished image. A stream without either is incomplete. The
// handling of ctx is described at [common.DecodeTargetStreamFrames].
func DecodeStream(ctx context.Context, frames iter.Seq2[common.SSEFrame, error]) iter.Seq2[StreamItem, error] {
	isTerminal := func(event *jsonx.Object) bool { return IsErrorEvent(event) || IsCompletedEvent(event) }
	return openaicommon.DecodeItems(ctx, frames, "OpenAI Images", isTerminal, "Image backend stream ended without a completed image.")
}

// FrameToSSE encodes a frame for a client. There is none for the end marker.
func FrameToSSE(frame common.ProtocolFrame[*jsonx.Object]) (sse common.SSEFrame, ok bool) {
	if frame.Done {
		return common.SSEFrame{}, false
	}
	return openaicommon.FrameToSSE(frame), true
}

// EventAccumulator reassembles the events of a stream into a response.
type EventAccumulator struct {
	completed bool
	created   jsonx.Value
	images    *jsonx.Array
	details   map[string]string // the values of detailKeys that are known
	usage     *jsonx.Object
}

var detailKeys = []string{"background", "output_format", "size", "quality"}

// NewEventAccumulator returns an accumulator for one response.
func NewEventAccumulator() *EventAccumulator {
	return &EventAccumulator{created: jsonx.Int(0), images: jsonx.NewArray(), details: map[string]string{}}
}

// Accept applies one event. Only those with a finished image matter.
func (a *EventAccumulator) Accept(event *jsonx.Object) {
	if !IsCompletedEvent(event) {
		return
	}
	a.completed = true
	if created, ok := event.Number("created_at"); ok {
		a.created = created
	}
	if image, _ := event.String("b64_json"); image != "" {
		a.images.Append(jsonx.NewObject(jsonx.M("b64_json", image)))
	}
	for _, key := range detailKeys {
		if value, ok := event.String(key); ok {
			a.details[key] = value
		}
	}
	if usage, ok := event.Object("usage"); ok {
		a.usage = usage
	}
}

// Result returns the response, or nil if no image is finished. Images of later
// events are added to it.
func (a *EventAccumulator) Result() *jsonx.Object {
	if !a.completed {
		return nil
	}
	result := jsonx.NewObject(jsonx.M("created", a.created), jsonx.M("data", a.images))
	for _, key := range detailKeys {
		if value, ok := a.details[key]; ok {
			result.Set(key, value)
		}
	}
	if a.usage != nil {
		result.Set("usage", a.usage)
	}
	return result
}

// CollectResult reassembles a complete stream. An error event is returned as a
// [*common.EventError], even after a finished image.
func CollectResult(frames iter.Seq2[common.ProtocolFrame[*jsonx.Object], error]) (*jsonx.Object, error) {
	accumulator := NewEventAccumulator()
	for frame, err := range frames {
		if err != nil {
			return nil, err
		}
		if frame.Done {
			continue
		}
		if IsErrorEvent(frame.Event) {
			message, ok := common.OpenAIErrorPayloadMessage(frame.Event)
			if !ok {
				message = "Image stream reported an error."
			}
			return nil, &common.EventError{Message: message, Event: frame.Event}
		}
		accumulator.Accept(frame.Event)
	}
	result := accumulator.Result()
	if result == nil {
		return nil, errors.New("Image stream ended without a completed event.")
	}
	return result, nil
}
