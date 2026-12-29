// Package openaiaudio implements the wire protocol of the OpenAI Audio
// Transcriptions API: decoding its event stream and encoding its requests.
//
// Events are *jsonx.Object values with the member names of the API.
package openaiaudio

import (
	"context"
	"iter"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaicommon"
)

// StreamItem is an event with the frame that it came in. The event can also be
// an OpenAI error body.
type StreamItem = openaicommon.StreamItem

// IsDoneEvent reports whether event has the complete transcript.
func IsDoneEvent(event jsonx.Value) bool {
	object, _ := event.(*jsonx.Object)
	kind, _ := object.String("type")
	_, ok := object.String("text")
	return ok && kind == "transcript.text.done"
}

// DecodeStream decodes the events of an upstream response and stops reading
// after an error or the complete transcript. A stream without either is
// incomplete. The handling of ctx is described at
// [common.DecodeTargetStreamFrames].
func DecodeStream(ctx context.Context, frames iter.Seq2[common.SSEFrame, error]) iter.Seq2[StreamItem, error] {
	isTerminal := func(event *jsonx.Object) bool {
		_, isError := common.OpenAIErrorPayloadMessage(event)
		return isError || IsDoneEvent(event)
	}
	return openaicommon.DecodeItems(ctx, frames, "OpenAI Audio Transcriptions", isTerminal,
		"OpenAI Transcriptions stream ended without a transcript.text.done event.")
}

// TranscriptionRequest is the form of a request in its original order. It is not
// modified, so that it can be sent several times.
type TranscriptionRequest struct {
	Entries []common.HTTPMultipartPart
}

// ModelFieldBody encodes a request for an upstream that expects the model in the
// form.
func (r *TranscriptionRequest) ModelFieldBody(model string) common.HTTPRequestBody {
	body := r.ModelPathBody()
	body.Parts = append(body.Parts, common.HTTPMultipartPart{Name: "model", Value: model})
	return body
}

// ModelPathBody encodes a request for an upstream that expects the model in the
// URL.
func (r *TranscriptionRequest) ModelPathBody() common.HTTPRequestBody {
	parts := make([]common.HTTPMultipartPart, 0, len(r.Entries)+1)
	for _, entry := range r.Entries {
		if entry.Name != "model" {
			parts = append(parts, entry)
		}
	}
	return common.HTTPRequestBody{Kind: common.BodyMultipart, Parts: parts}
}
