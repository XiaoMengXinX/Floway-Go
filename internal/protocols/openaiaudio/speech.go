package openaiaudio

import (
	"context"
	"iter"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaicommon"
)

// SpeechItem contains a binary chunk or an SSE frame, indicated by Event.
type SpeechItem struct {
	Bytes []byte
	Frame common.SSEFrame
	Event *jsonx.Object
}

func IsSpeechDone(event *jsonx.Object) bool {
	return event.Field("type") == "speech.audio.done"
}

func IsSpeechDelta(event *jsonx.Object) bool {
	_, ok := event.String("audio")
	return ok && event.Field("type") == "speech.audio.delta"
}

// DecodeSpeechStream stops at the done event or an in-band error. An EOF
// before either is incomplete, even if an upstream sent an SSE [DONE] marker.
func DecodeSpeechStream(ctx context.Context, frames iter.Seq2[common.SSEFrame, error]) iter.Seq2[SpeechItem, error] {
	terminal := func(event *jsonx.Object) bool {
		_, isError := common.OpenAIErrorPayloadMessage(event)
		return isError || IsSpeechDone(event)
	}
	items := openaicommon.DecodeItems(ctx, frames, "OpenAI Audio Speech", terminal,
		"OpenAI Audio Speech stream ended without a speech.audio.done event.")
	return func(yield func(SpeechItem, error) bool) {
		for item, err := range items {
			if !yield(SpeechItem{Frame: item.Frame, Event: item.Event}, err) {
				return
			}
		}
	}
}
