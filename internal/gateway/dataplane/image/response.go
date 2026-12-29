package image

import (
	"context"
	"errors"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func editWantsStream(v any) bool {
	text, _ := v.(string)
	return v == true || strings.ToLower(jsonx.Trim(text)) == "true"
}

func collectStreamStage(op core.ProtocolOp) *pipeline.Step {
	options := common.CollectStreamOptions[openaiimages.StreamItem, *jsonx.Object]{
		CreateCollector: newStreamCollector,
		RenderStreamError: func(err error) core.OperationResult {
			return common.ProtocolError(502, common.OpenAIInternalErrorPayload(err), nil)
		},
	}
	return pipeline.MustStep(pipeline.StepDef{
		Name:     "gateway:" + op.Slug() + ":collect-stream",
		Request:  pipeline.Edge{Needs: pipeline.Spec{core.Payload.Required()}},
		Response: pipeline.Edge{Needs: common.GatewayCoreResponse, Provides: common.GatewayCoreResponse},
		Execute: func(_ context.Context, req pipeline.Record, s *pipeline.StepScope) (pipeline.Record, error) {
			var wants bool
			switch v := core.Payload.Get(req).(type) {
			case *openaiimages.EditsRequest:
				wants = editWantsStream(v.Parameters.Field("stream"))
			case *jsonx.Object:
				wants = v.Field("stream") == true
			}
			res, err := s.Next(req).Wait()
			if err != nil || wants {
				return res, err
			}
			r := core.Response.Get(res)
			if !r.OK() || !pipeline.IsStream(r.Value.Body) {
				return res, nil
			}
			result, err := common.CollectOperationStreamResponse(&s.StageScope, r, options)
			if err != nil {
				return pipeline.Record{}, err
			}
			return res.With(core.Response.Of(result)), nil
		},
	})
}

func inBandErrorToProtocolError(event *jsonx.Object, head core.ResponseHead, message string) core.OperationResult {
	if detail, ok := event.Object("error"); ok {
		return common.ProtocolError(common.OpenAIErrorHTTPStatus(detail), jsonx.NewObject(jsonx.M("error", detail)), head.Headers)
	}
	body := protocol.OpenAIErrorBody(message, "server_error", jsonx.NewObject(jsonx.M("code", "bad_gateway")))
	return common.ProtocolError(502, body, head.Headers)
}

func newStreamCollector(head core.ResponseHead, d *dump.DumpAccumulator) common.StreamCollector[openaiimages.StreamItem, *jsonx.Object] {
	acc := openaiimages.NewEventAccumulator()
	var failure *jsonx.Object
	return common.StreamCollector[openaiimages.StreamItem, *jsonx.Object]{
		Push: func(item openaiimages.StreamItem) error {
			if failure != nil {
				return nil
			}
			if openaiimages.IsErrorEvent(item.Event) {
				failure = item.Event
			} else {
				acc.Accept(item.Event)
			}
			return nil
		},
		Finish: func() (pipeline.Result[*jsonx.Object], error) {
			var cause error
			var result core.OperationResult
			if failure != nil {
				message, ok := protocol.OpenAIErrorPayloadMessage(failure)
				if !ok {
					message = "Image upstream stream reported an error."
				}
				cause = &protocol.EventError{Message: message, Event: failure}
				result = inBandErrorToProtocolError(failure, head, message)
			} else if body := acc.Result(); body != nil {
				return pipeline.Ok(body), nil
			} else {
				cause = errors.New("Image upstream stream ended without a completed image.")
				result = common.ProtocolError(502, protocol.OpenAIErrorBody(cause.Error(), "server_error", nil), head.Headers)
			}
			if d != nil {
				if err := d.Failed(cause); err != nil {
					return pipeline.Result[*jsonx.Object]{}, err
				}
			}
			return pipeline.Err[*jsonx.Object](result.Err), nil
		},
	}
}

func encodeStage(op core.ProtocolOp) *pipeline.Step {
	return common.NewEncodeProtocolResponseStage(common.EncodeProtocolResponseOptions[openaiimages.StreamItem]{
		Name: "gateway:" + op.Slug() + ":encode-protocol-response", WrapNonJSON: common.WrapNonJSONAPIError,
		CreateSSEHandlers: func(_ pipeline.Record, s *pipeline.StageScope) common.SSEStreamHandlers[openaiimages.StreamItem, *pipeline.StageScope] {
			d := pipeline.ServicesOf[*common.GatewayServices](s).Dump
			return common.SSEStreamHandlers[openaiimages.StreamItem, *pipeline.StageScope]{
				PanicLogMessage: "Mid-stream panic while encoding OpenAI Images SSE",
				OnEvent: func(item openaiimages.StreamItem, _ *pipeline.StageScope) ([]protocol.SSEFrame, error) {
					if d != nil {
						d.Frame(jsonx.NewObject(jsonx.M("type", "event"), jsonx.M("event", item.Event)))
						if openaiimages.IsErrorEvent(item.Event) {
							if err := d.Failed("Upstream SSE reported an error"); err != nil {
								return nil, err
							}
						}
					}
					return []protocol.SSEFrame{item.Frame}, nil
				},
				OnError: func(err error, _ *pipeline.StageScope) []protocol.SSEFrame {
					return []protocol.SSEFrame{common.EncodeOpenAISSEFailure(err, d)}
				},
			}
		},
	})
}
