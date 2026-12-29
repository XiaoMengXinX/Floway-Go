package common

import (
	"context"
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type StampResponseIDOptions[T any] struct {
	Name        any // Optional string. nil selects the default stage name.
	GenerateID  func() string
	StampEvent  func(T, string) T
	StampScalar func(any, string) any
}

func wrapStampedStream[T any](scope *pipeline.StageScope, body pipeline.Stream[T], id string, stamp func(T, string) T) (pipeline.Stream[T], error) {
	return pipeline.NewStream(scope, pipeline.StreamOptions{MoveResources: []pipeline.Resource{body}}, func(_ context.Context, producer *pipeline.StageScope, yield pipeline.Yield[T]) (resultErr error) {
		reader, err := body.Open(producer)
		if err != nil {
			return err
		}
		defer func() {
			if err := reader.Discard(); err != nil {
				resultErr = err
			}
		}()
		for item, err := range reader.All() {
			if err != nil {
				return err
			}
			if item.Err != nil {
				yield(item)
				return nil
			}
			item.Value = stamp(item.Value, id)
			yield(item)
		}
		return nil
	})
}

func NewStampResponseIDStage[T any](op core.ProtocolOp, options StampResponseIDOptions[T]) *pipeline.Step {
	name := stageName(options.Name, "gateway:"+op.Slug()+":stamp-response-id")
	return pipeline.MustStep(pipeline.StepDef{
		Name:     name,
		Response: pipeline.Edge{Needs: GatewayCoreResponse, Provides: GatewayCoreResponse},
		Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
			res, err := scope.Next(req).Wait()
			if err != nil {
				return pipeline.Record{}, err
			}
			response := core.Response.Get(res)
			if !response.OK() {
				return res, nil
			}
			id := options.GenerateID()
			body := response.Value.Body
			if stream, ok := pipeline.AsStream[T](body); ok {
				body, err = wrapStampedStream(&scope.StageScope, stream, id, options.StampEvent)
				if err != nil {
					return pipeline.Record{}, err
				}
			} else {
				if options.StampScalar == nil {
					return pipeline.Record{}, fmt.Errorf("%s: expected stream response", name)
				}
				body = options.StampScalar(body, id)
			}
			return res.With(core.Response.Of(core.OperationOK(response.Value.Head, body))), nil
		},
	})
}
