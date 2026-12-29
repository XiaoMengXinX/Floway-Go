package openaicommon

import (
	"context"
	"iter"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// StreamItem is an event with the frame that it came in, for passing it on
// unchanged.
type StreamItem struct {
	Frame common.SSEFrame
	Event *jsonx.Object
}

// DecodeItems decodes the events of a stream up to the first one for which
// isTerminal returns true. Without one, even if [DONE] is received, the stream is
// incomplete, which cutOffMessage describes.
func DecodeItems(ctx context.Context, frames iter.Seq2[common.SSEFrame, error], protocol string, isTerminal func(*jsonx.Object) bool, cutOffMessage string) iter.Seq2[StreamItem, error] {
	return func(yield func(StreamItem, error) bool) {
		for frame, err := range common.DecodeTargetStreamFrames(ctx, frames, common.TargetStreamOptions{Protocol: protocol}) {
			if err != nil {
				yield(StreamItem{}, err)
				return
			}
			if frame.Done {
				break
			}
			if !yield(StreamItem{frame.Frame, frame.Data}, nil) || isTerminal(frame.Data) {
				return
			}
		}
		yield(StreamItem{}, CutOffError(ctx, cutOffMessage))
	}
}
