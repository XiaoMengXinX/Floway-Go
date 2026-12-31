package common

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

var EncodeHTTPStage = pipeline.MustStep(pipeline.StepDef{
	Name: "gateway:encode-http",
	Response: pipeline.Edge{
		Needs:    pipeline.Spec{InboundHTTPFramed.Required(), InboundHTTPEarlyStreamCommitted.Optional()},
		Consumes: pipeline.Keys{InboundHTTPFramed, InboundHTTPEarlyStreamCommitted},
		Provides: InboundHTTPResponse,
	},
	Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
		res, err := scope.Next(req).Wait()
		if err != nil {
			return pipeline.Record{}, err
		}
		framed := InboundHTTPFramed.Get(res)
		head := framed.Head
		var stream *pipeline.Stream[protocol.SSEFrame]
		switch {
		case framed.Stream != nil:
			head.Headers = SSEResponseHeaders(head)
			early, _ := InboundHTTPEarlyStreamCommitted.Lookup(res)
			if early {
				head.Headers = head.Headers.With(pipeline.Plain("x-accel-buffering", "no"))
			}
			wrapped, err := WithSSEKeepAlive(&scope.StageScope, *framed.Stream, framed.KeepAliveFrame, early)
			if err != nil {
				return pipeline.Record{}, err
			}
			stream = &wrapped
		case framed.Body.Kind == protocol.BodyJSON:
			head.Headers, err = JSONResponseHeaders(head)
			if err != nil {
				return pipeline.Record{}, err
			}
		default:
			head.Headers = FilterResponseHeaders(head.Headers, false)
		}
		value := InboundHTTPResponseValue(head, framed.Body, stream)
		value.Bytes = framed.Bytes
		return res.Without(InboundHTTPFramed, InboundHTTPEarlyStreamCommitted).With(InboundHTTPResponseKey.Of(value)), nil
	},
})
