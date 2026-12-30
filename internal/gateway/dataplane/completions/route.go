package completions

import (
	"context"
	"crypto/rand"
	"encoding/hex"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaicompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	upstream "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

var openaiStreamUsageSpace = pipeline.DefineSpace()
var includeUsage = pipeline.NewKey[bool]("includeUsage")

var ParseOpenAICompletionsHTTPStage = pipeline.MustStep(pipeline.StepDef{
	Name: "gateway:openai-completions:parse-http",
	Request: pipeline.Edge{
		Needs:    pipeline.Spec{common.InboundHTTPURL.Required(), common.InboundHTTPMethod.Required(), common.InboundHTTPBody.Required()},
		Consumes: pipeline.Keys{common.InboundHTTPURL, common.InboundHTTPMethod, common.InboundHTTPBody},
		Provides: pipeline.Spec{common.ModelID.Required(), core.Payload.Required(), common.Stream.Required(), includeUsage.Required()},
	},
	ShortCircuit: common.InboundHTTPResponse,
	Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
		body := common.InboundHTTPBody.Get(req)
		o, _ := body.Value.(*jsonx.Object)
		id, _ := o.String("model")
		var message string
		switch {
		case body.Kind != common.BodyJSON:
			message = "OpenAI Completions request body must be valid JSON."
		case o == nil:
			message = "OpenAI Completions request body must be an object."
		case id == "":
			message = "OpenAI Completions request body must include a model string."
		}
		if message != "" {
			if d := pipeline.ServicesOf[*common.GatewayServices](scope).Dump; d != nil {
				d.Error("gateway")
			}
			return common.JSONErrorHTTPResponse(400, protocol.OpenAIErrorBody(message, protocol.OpenAIInvalidRequestError, nil), nil), nil
		}
		payload := o.ShallowCopy()
		payload.Delete("model")
		options, _ := o.Object("stream_options")
		next := req.Without(common.InboundHTTPURL, common.InboundHTTPMethod, common.InboundHTTPBody)
		return scope.Next(next.With(
			common.ModelID.Of(id), core.Payload.Of(payload),
			common.Stream.Of(o.Field("stream") == true),
			includeUsage.Of(options.Field("include_usage") == true),
		)).Wait()
	},
})

var OpenAICompletionsRoute = common.DefineHTTPRoute(pipeline.MustCompose(pipeline.PipelineDef{
	Name:    "gateway:openai-completions",
	Spaces:  []*pipeline.Space{common.GatewaySpace, core.UpstreamSpace, core.OpenAICompletions.Space(), openaiStreamUsageSpace},
	Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse,
	Stages: []pipeline.Stage{
		ParseOpenAICompletionsHTTPStage, common.EncodeHTTPStage, EncodeOpenAICompletionsResponseStage,
		common.NewEarlyStreamStage(core.OpenAICompletions, common.EarlyStreamOptions[*jsonx.Object]{ToErrorEvent: common.OperationErrorToOpenAIErrorEvent}),
		common.NewStampResponseIDStage(core.OpenAICompletions, common.StampResponseIDOptions[*jsonx.Object]{
			GenerateID:  func() string { var id [16]byte; rand.Read(id[:]); return "cmpl-" + hex.EncodeToString(id[:]) },
			StampScalar: func(v any, id string) any { return stamp(v.(*jsonx.Object), id) },
			StampEvent: func(v *jsonx.Object, id string) *jsonx.Object {
				if wire.IsErrorEvent(v) {
					return v
				}
				return stamp(v, id)
			},
		}),
		common.NewResolveCandidatesStage(common.ResolveCandidatesOptions{
			Kind: upstream.Generation,
			Supports: func(c catalog.ModelCandidate) bool {
				endpoints, _ := c.Model.Object("endpoints")
				return endpoints.Has("openaiCompletions") && upstream.SupportsTextOutput(c.Model)
			},
			MissingModelError: func(id string) core.OperationResult {
				return common.LocalAPIError(404, "Model "+id+" is not available on any configured upstream.", nil)
			},
			UnsupportedModelError: func(id string) core.OperationResult {
				return common.LocalAPIError(400, "Model "+id+" does not support the /completions endpoint.", nil)
			},
		}),
		common.RunFailoverStage,
		common.NewRetainAttemptStage(core.OpenAICompletions), common.NewRecordMeteringStage(core.OpenAICompletions, common.RecordMeteringOptions{
			Operation: "text_completion", IsInBandError: wire.IsErrorEvent, Usage: OpenAICompletionsUsageOptions,
		}),
		forceOpenAICompletionsStreamUsageStage,
		common.NewDispatchUpstreamStage(core.OpenAICompletions, common.DispatchUpstreamOptions{UnsupportedUpstreamError: common.OpenAIUnsupportedUpstreamError(core.OpenAICompletions)}),
	},
}), common.RenderOpenAIHostError)

func stamp(v *jsonx.Object, id string) *jsonx.Object {
	out := v.ShallowCopy()
	out.Set("id", id)
	return out
}

var forceOpenAICompletionsStreamUsageStage = pipeline.MustStep(pipeline.StepDef{
	Name:    "gateway:openai-completions:force-stream-usage",
	Request: pipeline.Edge{Needs: pipeline.Spec{includeUsage.Required(), core.Payload.Required()}, Consumes: pipeline.Keys{includeUsage}, Provides: pipeline.Spec{core.Payload.Required()}},
	Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
		payload := core.Payload.Get(req).(*jsonx.Object)
		if payload.Field("stream") == true && !includeUsage.Get(req) {
			options, _ := jsvalue.OwnProperties(payload.Field("stream_options"))
			options = options.ShallowCopy()
			options.Set("include_usage", true)
			payload = payload.ShallowCopy()
			payload.Set("stream_options", options)
		}
		return scope.Next(req.Without(includeUsage).With(core.Payload.Of(payload))).Wait()
	},
})

var doneFrame = protocol.NewSSEFrame("[DONE]")

var EncodeOpenAICompletionsResponseStage = common.NewEncodeProtocolResponseStage(common.EncodeProtocolResponseOptions[*jsonx.Object]{
	Name:        "gateway:openai-completions:encode-protocol-response",
	Needs:       pipeline.Spec{includeUsage.Required()},
	WrapNonJSON: common.WrapNonJSONAPIError,
	CreateSSEHandlers: func(req pipeline.Record, scope *pipeline.StageScope) common.SSEStreamHandlers[*jsonx.Object, *pipeline.StageScope] {
		dump := pipeline.ServicesOf[*common.GatewayServices](scope).Dump
		failed := false
		return common.SSEStreamHandlers[*jsonx.Object, *pipeline.StageScope]{
			PanicLogMessage: "Mid-stream panic while encoding OpenAI Completions SSE response",
			OnEvent: func(event *jsonx.Object, _ *pipeline.StageScope) ([]protocol.SSEFrame, error) {
				if dump != nil {
					dump.Frame(jsonx.NewObject(jsonx.M("type", "event"), jsonx.M("event", event)))
				}
				if wire.IsErrorEvent(event) {
					failed = true
					if dump != nil {
						if err := dump.Failed("Upstream SSE reported an error"); err != nil {
							return nil, err
						}
					}
				} else if !includeUsage.Get(req) && protocol.IsOpenAIUsageOnlyEventShape(event) {
					return nil, nil
				}
				return []protocol.SSEFrame{protocol.NewSSEFrame(protocol.JSONText(event))}, nil
			},
			OnEOF: func(*pipeline.StageScope) ([]protocol.SSEFrame, error) {
				if failed {
					return nil, nil
				}
				if dump != nil {
					dump.Frame(jsonx.NewObject(jsonx.M("type", "done")))
				}
				return []protocol.SSEFrame{doneFrame}, nil
			},
			OnError: func(err error, _ *pipeline.StageScope) []protocol.SSEFrame {
				return []protocol.SSEFrame{common.EncodeOpenAISSEFailure(err, dump)}
			},
		}
	},
})
