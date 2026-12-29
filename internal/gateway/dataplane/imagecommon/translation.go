package imagecommon

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/images"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

// TranslationOptions describes the target wire events and the source event format.
type TranslationOptions[T, U any] struct {
	TargetAPI              core.ProtocolOp
	TranslateError         images.ErrorTranslator
	TranslateEvents        func(images.Frames) images.Frames
	UnwrapTargetEvent      func(T) *jsonx.Object
	WrapSourceEvent        func(*jsonx.Object) U
	ScalarToFrames         func(*jsonx.Object) ([]images.Frame, error)
	RenderEmptyScalarError func(core.ResponseHead) core.OperationResult
}

func translated(op core.ProtocolOp, result core.OperationResult) pipeline.Record {
	return pipeline.NewRecord(core.Response.Of(result), common.UpstreamTranslation.Of(common.UpstreamTranslationMeta{TargetAPI: string(op)}))
}

func ExecuteImageStreamTranslation[T, U any](scope *pipeline.StageScope, result core.OperationResult, o TranslationOptions[T, U]) (pipeline.Record, error) {
	if !result.OK() {
		return common.TranslateUpstreamError(core.OperationErrorOf(result), common.TranslateErrorOptions{TargetAPI: string(o.TargetAPI), TranslateError: o.TranslateError})
	}
	target, _ := pipeline.AsStream[T](result.Value.Body)
	stream, err := common.BridgeTranslatedStream(scope, target, common.TranslateStreamOptions[T, U]{TranslateEvents: o.TranslateEvents, UnwrapTargetEvent: o.UnwrapTargetEvent, WrapSourceEvent: o.WrapSourceEvent})
	if err != nil {
		return pipeline.Record{}, err
	}
	return translated(o.TargetAPI, core.OperationOK(result.Value.Head, stream)), nil
}

// ExecuteImageResponseTranslation checks scalar results before failover selects a winner.
// Translation of individual events starts only when the consumer opens the stream.
func ExecuteImageResponseTranslation[T, U any](scope *pipeline.StageScope, result core.OperationResult, o TranslationOptions[T, U]) (pipeline.Record, error) {
	if !result.OK() || pipeline.IsStream(result.Value.Body) {
		return ExecuteImageStreamTranslation(scope, result, o)
	}
	head := result.Value.Head
	frames, err := o.ScalarToFrames(result.Value.Body.(*jsonx.Object))
	if err != nil {
		return pipeline.Record{}, err
	}
	if frames == nil {
		return translated(o.TargetAPI, o.RenderEmptyScalarError(head)), nil
	}
	stream, err := pipeline.NewStream(scope, pipeline.StreamOptions{}, func(ctx context.Context, _ *pipeline.StageScope, yield pipeline.Yield[U]) error {
		input := func(send func(images.Frame, error) bool) {
			for _, frame := range frames {
				if ctx.Err() != nil || !send(frame, nil) {
					return
				}
			}
		}
		for frame, err := range o.TranslateEvents(input) {
			if ctx.Err() != nil {
				return nil
			}
			if err != nil {
				return err
			}
			if frame.Done {
				break
			}
			yield.Ok(o.WrapSourceEvent(frame.Event))
		}
		return nil
	})
	if err != nil {
		return pipeline.Record{}, err
	}
	return translated(o.TargetAPI, core.OperationOK(head, stream)), nil
}
