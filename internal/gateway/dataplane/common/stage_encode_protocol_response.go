package common

import (
	"context"
	"fmt"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type EncodeProtocolResponseOptions[T any] struct {
	Name              string
	Needs             pipeline.Spec
	Consumes          pipeline.Keys
	EncodeScalar      func(any) (protocol.BufferedHTTPBody, error)
	OKHeaders         func(pipeline.Headers) pipeline.Headers
	SSEStatus         int
	KeepAliveFrame    *protocol.SSEFrame
	KeepAliveFrameFor func(*contracts.ClientSettings) *protocol.SSEFrame
	CreateSSEHandlers func(pipeline.Record, *pipeline.StageScope) SSEStreamHandlers[T, *pipeline.StageScope]
	RenderError       func(*core.OperationError) (HTTPResponseValue, error)
	WrapNonJSON       func(string, int) *jsonx.Object
}

func resolveErrorRenderer[T any](o EncodeProtocolResponseOptions[T]) func(*core.OperationError) (HTTPResponseValue, error) {
	if o.RenderError != nil {
		return o.RenderError
	}
	return func(e *core.OperationError) (HTTPResponseValue, error) {
		return RenderOperationErrorResponse(e, o.WrapNonJSON)
	}
}

var emptyNeededInput pipeline.Record

func createRequestSplitter(needs pipeline.Spec, consumes pipeline.Keys) func(pipeline.Record) (pipeline.Record, pipeline.Record) {
	if len(needs) == 0 {
		return func(req pipeline.Record) (pipeline.Record, pipeline.Record) { return emptyNeededInput, req }
	}
	needs, consumes = slices.Clone(needs), slices.Clone(consumes)
	return func(req pipeline.Record) (pipeline.Record, pipeline.Record) {
		needed := req.Project(needs)
		if len(consumes) > 0 {
			req = req.Without(consumes...)
		}
		return needed, req
	}
}

func buildProtocolResponseEncoder[T any](o EncodeProtocolResponseOptions[T]) func(core.OperationResult, pipeline.Record, *pipeline.StageScope) (HTTPResponseValue, error) {
	render := resolveErrorRenderer(o)
	return func(response core.OperationResult, needed pipeline.Record, scope *pipeline.StageScope) (HTTPResponseValue, error) {
		if !response.OK() {
			return render(core.OperationErrorOf(response))
		}
		head, body := response.Value.Head, response.Value.Body
		if o.OKHeaders != nil {
			head.Headers = o.OKHeaders(head.Headers)
		}
		stream, ok := pipeline.AsStream[T](body)
		if !ok {
			buffered := protocol.BufferedHTTPBody{Kind: protocol.BodyJSON, Value: body}
			if o.EncodeScalar != nil {
				var err error
				buffered, err = o.EncodeScalar(body)
				if err != nil {
					return HTTPResponseValue{}, err
				}
			}
			return InboundHTTPResponseValue(head, buffered, nil), nil
		}
		if o.CreateSSEHandlers == nil {
			return HTTPResponseValue{}, fmt.Errorf("%s: expected scalar response", o.Name)
		}
		framed, err := FrameSSEStream(scope, stream, func(p *pipeline.StageScope) SSEStreamHandlers[T, *pipeline.StageScope] {
			return o.CreateSSEHandlers(needed, p)
		})
		if err != nil {
			return HTTPResponseValue{}, err
		}
		frame := o.KeepAliveFrame
		if o.KeepAliveFrameFor != nil {
			frame = o.KeepAliveFrameFor(pipeline.ServicesOf[*GatewayServices](scope).Auth.ClientSettings)
		}
		if o.SSEStatus != 0 {
			head.Status = o.SSEStatus
		}
		return HTTPResponseValue{Head: head, Body: protocol.BufferedHTTPBody{Kind: "sse"}, Stream: &framed, KeepAliveFrame: frame}, nil
	}
}

func encodeProtocolStage[T any](o EncodeProtocolResponseOptions[T], key pipeline.Key[core.OperationResult]) *pipeline.Step {
	split := createRequestSplitter(o.Needs, o.Consumes)
	encode := buildProtocolResponseEncoder(o)
	return pipeline.MustStep(pipeline.StepDef{
		Name:     o.Name,
		Request:  pipeline.Edge{Needs: o.Needs, Consumes: o.Consumes},
		Response: pipeline.Edge{Needs: pipeline.Spec{key.Required()}, Consumes: pipeline.Keys{key}, Provides: pipeline.Spec{InboundHTTPFramed.Required()}},
		Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
			needed, next := split(req)
			res, err := scope.Next(next).Wait()
			if err != nil {
				return pipeline.Record{}, err
			}
			framed, err := encode(key.Get(res), needed, &scope.StageScope)
			if err != nil {
				return pipeline.Record{}, err
			}
			return res.Without(key).With(InboundHTTPFramed.Of(framed)), nil
		},
	})
}

func NewEncodeProtocolResponseStage[T any](o EncodeProtocolResponseOptions[T]) *pipeline.Step {
	return encodeProtocolStage(o, core.Response)
}

func NewEncodeInboundProtocolResponseStage[T any](o EncodeProtocolResponseOptions[T]) *pipeline.Step {
	return encodeProtocolStage(o, InboundResponse)
}
