package common

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type StreamCollector[T, R any] struct {
	Push   func(T) error
	Finish func() (pipeline.Result[R], error)
}

// CollectStream distinguishes a failed item from failure of the producer or collector.
func CollectStream[T, R any](scope pipeline.Holder, stream pipeline.Stream[T], collector StreamCollector[T, R], onStreamError func(error) error) (pipeline.Result[R], error) {
	reader, err := stream.Open(scope)
	if err != nil {
		return pipeline.Result[R]{}, err
	}
	defer func() {
		if reader != nil {
			reader.Discard()
		}
	}()
	for item, err := range reader.All() {
		if err != nil {
			return pipeline.Result[R]{}, err
		}
		if item.Err != nil {
			err := reader.Discard()
			reader = nil
			if err != nil {
				return pipeline.Result[R]{}, err
			}
			return pipeline.Err[R](onStreamError(item.Err)), nil
		}
		if err := collector.Push(item.Value); err != nil {
			return pipeline.Result[R]{}, err
		}
	}
	return collector.Finish()
}

type CollectStreamOptions[T, R any] struct {
	Name              any // Optional string. nil selects the default stage name.
	CreateCollector   func(core.ResponseHead, *dump.DumpAccumulator) StreamCollector[T, R]
	RenderStreamError func(error) core.OperationResult
}

func CollectOperationStreamResponse[T, R any](scope *pipeline.StageScope, response core.OperationResult, options CollectStreamOptions[T, R]) (core.OperationResult, error) {
	if !response.OK() {
		return response, nil
	}
	d := pipeline.ServicesOf[*GatewayServices](scope).Dump
	head := response.Value.Head
	stream, _ := pipeline.AsStream[T](response.Value.Body)
	collector := options.CreateCollector(head, d)
	result, err := CollectStream(scope, stream, collector, func(failure error) error {
		if IsAbortedOperationStreamError(failure) || scope.Context().Err() != nil {
			return &core.OperationError{Kind: core.FailureAborted}
		}
		cause := OperationStreamErrorToError(failure)
		if d != nil {
			if err := d.Failed(cause); err != nil {
				return err
			}
		}
		return options.RenderStreamError(cause).Err
	})
	if err != nil {
		return core.OperationResult{}, err
	}
	if result.Err != nil {
		if _, ok := result.Err.(*core.OperationError); !ok {
			return core.OperationResult{}, result.Err
		}
		return pipeline.Err[core.OperationResponse](result.Err), nil
	}
	return core.OperationOK(head, result.Value), nil
}

func NewCollectStreamStage[T, R any](op core.ProtocolOp, options CollectStreamOptions[T, R]) *pipeline.Step {
	name := stageName(options.Name, "gateway:"+op.Slug()+":collect-stream")
	return pipeline.MustStep(pipeline.StepDef{
		Name:     name,
		Request:  pipeline.Edge{Needs: pipeline.Spec{Stream.Required()}, Consumes: pipeline.Keys{Stream}},
		Response: pipeline.Edge{Needs: GatewayCoreResponse, Consumes: pipeline.Keys{core.Response}, Provides: pipeline.Spec{InboundResponse.Required()}},
		Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
			res, err := scope.Next(req.Without(Stream)).Wait()
			if err != nil {
				return pipeline.Record{}, err
			}
			response := core.Response.Get(res)
			if !Stream.Get(req) {
				response, err = CollectOperationStreamResponse(&scope.StageScope, response, options)
				if err != nil {
					return pipeline.Record{}, err
				}
			}
			return res.Without(core.Response).With(InboundResponse.Of(response)), nil
		},
	})
}
