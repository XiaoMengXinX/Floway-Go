// Package audio serves OpenAI audio transcription requests.
package audio

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiaudio"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const op = core.OpenAIAudioTranscriptions

func parseForm(contentType string, body common.HTTPRequestBody) (model string, stream bool, message string) {
	const prefix = "OpenAI Audio Transcriptions request body must "
	if !protocol.IsMultipartFormDataMediaType(contentType) {
		return "", false, prefix + "use multipart/form-data."
	}
	if body.Kind != common.BodyMultipart {
		return "", false, prefix + "be valid multipart/form-data."
	}
	var file, invalidFile bool
	for _, part := range body.Parts {
		switch part.Name {
		case "model":
			if model == "" {
				if part.File != nil || part.Value == "" {
					return "", false, prefix + "include a model field."
				}
				model = part.Value
			}
		case "file":
			file = true
			invalidFile = invalidFile || part.File == nil
		case "stream":
			stream = stream || part.File == nil && part.Value == "true"
		}
	}
	if model == "" {
		return "", false, prefix + "include a model field."
	}
	if !file || invalidFile {
		return "", false, prefix + "include a file upload."
	}
	return model, stream, ""
}

var parseHTTPStage = pipeline.MustStep(pipeline.StepDef{
	Name:         "gateway:openai-audio-transcriptions:parse-http",
	Request:      pipeline.Edge{Needs: common.InboundHTTPRequest, Consumes: pipeline.Keys{common.InboundHTTPURL, common.InboundHTTPMethod, common.InboundHTTPBody}, Provides: pipeline.Spec{common.ModelID.Required(), core.Payload.Required(), common.Stream.Required()}},
	ShortCircuit: common.InboundHTTPResponse,
	Execute: func(_ context.Context, req pipeline.Record, s *pipeline.StepScope) (pipeline.Record, error) {
		ct, _, err := core.InboundHTTPHeaders.Get(req).Get("content-type")
		if err != nil {
			return pipeline.Record{}, err
		}
		body := common.InboundHTTPBody.Get(req)
		model, stream, message := parseForm(ct, body)
		if message != "" {
			if d := pipeline.ServicesOf[*common.GatewayServices](s).Dump; d != nil {
				d.Error("gateway")
			}
			return common.JSONErrorHTTPResponse(400, protocol.OpenAIErrorBody(message, protocol.OpenAIInvalidRequestError, nil), nil), nil
		}
		next := req.Without(common.InboundHTTPURL, common.InboundHTTPMethod, common.InboundHTTPBody)
		return s.Next(next.With(common.ModelID.Of(model), core.Payload.Of(&openaiaudio.TranscriptionRequest{Entries: body.Parts}), common.Stream.Of(stream))).Wait()
	},
})

func isError(v any) bool {
	_, ok := protocol.OpenAIErrorPayloadMessage(v.(openaiaudio.StreamItem).Event)
	return ok
}

var encodeStage = common.NewEncodeProtocolResponseStage(common.EncodeProtocolResponseOptions[openaiaudio.StreamItem]{
	Name:        "gateway:openai-audio-transcriptions:encode-protocol-response",
	WrapNonJSON: common.WrapNonJSONAPIError, SSEStatus: 200,
	EncodeScalar: func(v any) (protocol.BufferedHTTPBody, error) { return v.(protocol.BufferedHTTPBody), nil },
	CreateSSEHandlers: func(_ pipeline.Record, s *pipeline.StageScope) common.SSEStreamHandlers[openaiaudio.StreamItem, *pipeline.StageScope] {
		d := pipeline.ServicesOf[*common.GatewayServices](s).Dump
		return common.SSEStreamHandlers[openaiaudio.StreamItem, *pipeline.StageScope]{
			PanicLogMessage: "Mid-stream panic while encoding OpenAI Audio Transcriptions SSE",
			OnEvent: func(item openaiaudio.StreamItem, _ *pipeline.StageScope) ([]protocol.SSEFrame, error) {
				if d != nil {
					d.Frame(jsonx.NewObject(jsonx.M("type", "event"), jsonx.M("event", item.Event)))
					if isError(item) {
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

var OpenAIAudioTranscriptionsRoute = common.DefineHTTPRoute(pipeline.MustCompose(pipeline.PipelineDef{
	Name: "gateway:openai-audio-transcriptions", Spaces: []*pipeline.Space{common.GatewaySpace, op.Space()},
	Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse,
	Stages: []pipeline.Stage{
		parseHTTPStage, common.EncodeHTTPStage, encodeStage,
		common.NewEarlyStreamStage(op, common.EarlyStreamOptions[openaiaudio.StreamItem]{ToErrorEvent: func(e *core.OperationError) openaiaudio.StreamItem {
			payload := common.OperationErrorToOpenAIErrorEvent(e)
			return openaiaudio.StreamItem{Event: payload, Frame: protocol.NewSSEFrame(protocol.JSONText(payload))}
		}}),
		common.NewResolveCandidatesStage(common.ResolveCandidatesOptions{
			Kind: shared.Transcription,
			Supports: func(c catalog.ModelCandidate) bool {
				endpoints, _ := c.Model.Object("endpoints")
				return endpoints.Has(string(op))
			},
			MissingModelError: func(id string) core.OperationResult {
				return common.LocalAPIError(404, "Model "+id+" is not available on any configured upstream.", nil)
			},
			UnsupportedModelError: func(id string) core.OperationResult {
				return common.LocalAPIError(400, "Model "+id+" does not support the "+sourceAPI+" endpoint.", nil)
			},
		}),
		common.RunFailoverStage,
		common.NewRetainAttemptStage(op), common.NewRecordMeteringStage(op, common.RecordMeteringOptions{Operation: "audio_transcription", IsInBandError: isError, Usage: OpenAIAudioTranscriptionsUsageOptions}),
		common.NewDispatchUpstreamStage(op, common.DispatchUpstreamOptions{UnsupportedUpstreamError: common.OpenAIUnsupportedUpstreamError(op)}),
	},
}), common.RenderOpenAIHostError)
