package audio

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiaudio"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const speechOp = core.OpenAIAudioSpeech

func parseSpeech(body common.HTTPRequestBody) (string, *jsonx.Object, bool, string) {
	const prefix = "OpenAI Audio Speech request body must "
	if body.Kind != common.BodyJSON {
		return "", nil, false, prefix + "be valid JSON."
	}
	obj, ok := body.Value.(*jsonx.Object)
	if !ok {
		return "", nil, false, prefix + "be an object."
	}
	model, ok := obj.String("model")
	if !ok || model == "" {
		return "", nil, false, prefix + "include a model string."
	}
	if _, ok := obj.String("input"); !ok {
		return "", nil, false, prefix + "include an input string."
	}
	payload := obj.ShallowCopy()
	payload.Delete("model")
	return model, payload, obj.Field("stream_format") == "sse", ""
}

var parseSpeechStage = pipeline.MustStep(pipeline.StepDef{
	Name: "gateway:openai-audio-speech:parse-http",
	Request: pipeline.Edge{
		Needs: common.InboundHTTPRequest, Consumes: pipeline.Keys{common.InboundHTTPURL, common.InboundHTTPMethod, common.InboundHTTPBody},
		Provides: pipeline.Spec{common.ModelID.Required(), core.Payload.Required(), common.Stream.Required()},
	},
	ShortCircuit: common.InboundHTTPResponse,
	Execute: func(_ context.Context, req pipeline.Record, s *pipeline.StepScope) (pipeline.Record, error) {
		model, payload, stream, message := parseSpeech(common.InboundHTTPBody.Get(req))
		if message != "" {
			if d := pipeline.ServicesOf[*common.GatewayServices](s).Dump; d != nil {
				d.Error("gateway")
			}
			return common.JSONErrorHTTPResponse(400, protocol.OpenAIErrorBody(message, protocol.OpenAIInvalidRequestError, nil), nil), nil
		}
		next := req.Without(common.InboundHTTPURL, common.InboundHTTPMethod, common.InboundHTTPBody)
		return s.Next(next.With(common.ModelID.Of(model), core.ObjectPayload.Of(payload), common.Stream.Of(stream))).Wait()
	},
})

func speechInBandError(v any) bool {
	item := v.(openaiaudio.SpeechItem)
	_, ok := protocol.OpenAIErrorPayloadMessage(item.Event)
	return ok
}

func speechSSEHandlers(s *pipeline.StageScope) common.SSEStreamHandlers[openaiaudio.SpeechItem, *pipeline.StageScope] {
	d := pipeline.ServicesOf[*common.GatewayServices](s).Dump
	return common.SSEStreamHandlers[openaiaudio.SpeechItem, *pipeline.StageScope]{
		PanicLogMessage: "Mid-stream panic while encoding OpenAI Audio Speech SSE",
		OnEvent: func(item openaiaudio.SpeechItem, _ *pipeline.StageScope) ([]protocol.SSEFrame, error) {
			if item.Event == nil {
				return nil, errors.New("Received raw audio chunk on an OpenAI Audio Speech SSE stream")
			}
			if d != nil {
				d.Frame(jsonx.NewObject(jsonx.M("type", "event"), jsonx.M("event", item.Event)))
				if speechInBandError(item) {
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
}

func encodeSpeechResponse(result core.OperationResult, early bool, s *pipeline.StageScope) (common.HTTPResponseValue, error) {
	if !result.OK() {
		return common.RenderOperationErrorResponse(core.OperationErrorOf(result), common.WrapNonJSONAPIError)
	}
	head := result.Value.Head
	ct, _, err := head.Headers.Get("content-type")
	if err != nil {
		return common.HTTPResponseValue{}, err
	}
	body, ok := pipeline.AsStream[openaiaudio.SpeechItem](result.Value.Body)
	if !ok {
		return common.HTTPResponseValue{}, errors.New("OpenAI Audio Speech response must be a stream")
	}
	if early || protocol.IsEventStreamMediaType(ct) {
		stream, err := common.FrameSSEStream(s, body, speechSSEHandlers)
		return common.HTTPResponseValue{Head: head, Body: protocol.BufferedHTTPBody{Kind: "sse"}, Stream: &stream}, err
	}
	binary, err := pipeline.TransformStream(s, body, func(item openaiaudio.SpeechItem, out *pipeline.Emitter[[]byte]) error {
		if item.Event != nil {
			return errors.New("Received SSE item on a raw OpenAI Audio Speech byte stream")
		}
		if len(item.Bytes) != 0 {
			out.Emit(item.Bytes)
		}
		return nil
	})
	return common.HTTPResponseValue{Head: head, Body: protocol.BufferedHTTPBody{Kind: protocol.BodyNone}, Bytes: &binary}, err
}

var encodeSpeechStage = pipeline.MustStep(pipeline.StepDef{
	Name: "gateway:openai-audio-speech:encode-protocol-response",
	Response: pipeline.Edge{
		Needs:    pipeline.Spec{core.Response.Required(), common.InboundHTTPEarlyStreamCommitted.Optional()},
		Consumes: pipeline.Keys{core.Response}, Provides: pipeline.Spec{common.InboundHTTPFramed.Required()},
	},
	Execute: func(_ context.Context, req pipeline.Record, s *pipeline.StepScope) (pipeline.Record, error) {
		res, err := s.Next(req).Wait()
		if err != nil {
			return pipeline.Record{}, err
		}
		early, _ := common.InboundHTTPEarlyStreamCommitted.Lookup(res)
		framed, err := encodeSpeechResponse(core.Response.Get(res), early, &s.StageScope)
		if err != nil {
			return pipeline.Record{}, err
		}
		return res.Without(core.Response).With(common.InboundHTTPFramed.Of(framed)), nil
	},
})

type speechUsage struct {
	entry common.UsageEntry
	done  bool
}

func (a *speechUsage) Observe(v any) error {
	event := v.(openaiaudio.SpeechItem).Event
	if !openaiaudio.IsSpeechDone(event) {
		return nil
	}
	a.done = true
	raw := event.Field("usage")
	if raw == nil || raw == jsonx.Undefined {
		return nil
	}
	if err := a.setTokenUsage(raw); err != nil {
		fmt.Fprintln(os.Stderr, "audio-speech: invalid usage in 2xx upstream SSE event for /audio/speech; usage row will be request-only", err)
	}
	return nil
}

func (a *speechUsage) setTokenUsage(raw jsonx.Value) error {
	u, ok := raw.(*jsonx.Object)
	if !ok {
		return errors.New("Audio speech usage must be an object")
	}
	names := [...]string{"input_tokens", "output_tokens", "total_tokens"}
	var values [len(names)]int64
	for i, name := range names {
		v, valid := jsonx.ReadSafeInteger(u.Field(name))
		if !valid || v < 0 {
			return fmt.Errorf("Audio speech token usage.%s must be a nonnegative safe integer", name)
		}
		values[i] = v
	}
	if values[2] != values[0]+values[1] {
		return errors.New("Audio speech token usage.total_tokens must equal input_tokens plus output_tokens")
	}
	a.entry.Quantities.Set(names[0], strconv.FormatInt(values[0], 10))
	a.entry.Quantities.Set(names[1], strconv.FormatInt(values[1], 10))
	return nil
}

func (a *speechUsage) Finish(s common.StreamUsageCompletionStatus) ([]common.UsageEntry, error) {
	if a.done || s.CompletedNormally {
		return []common.UsageEntry{a.entry}, nil
	}
	return nil, nil
}

var OpenAIAudioSpeechRoute = common.DefineHTTPRoute(pipeline.MustCompose(pipeline.PipelineDef{
	Name: "gateway:openai-audio-speech", Spaces: []*pipeline.Space{common.GatewaySpace, speechOp.Space()},
	Request: common.InboundHTTPRequest, Response: common.InboundHTTPResponse,
	Stages: []pipeline.Stage{
		parseSpeechStage, common.EncodeHTTPStage, encodeSpeechStage,
		common.NewEarlyStreamStage(speechOp, common.EarlyStreamOptions[openaiaudio.SpeechItem]{ToErrorEvent: func(e *core.OperationError) openaiaudio.SpeechItem {
			event := common.OperationErrorToOpenAIErrorEvent(e)
			return openaiaudio.SpeechItem{Event: event, Frame: protocol.NewSSEFrame(protocol.JSONText(event))}
		}}),
		common.NewResolveCandidatesStage(common.ResolveCandidatesOptions{
			Kind: shared.Speech,
			Supports: func(c catalog.ModelCandidate) bool {
				endpoints, _ := c.Model.Object("endpoints")
				return endpoints.Has(string(speechOp))
			},
			MissingModelError: func(id string) core.OperationResult {
				return common.LocalAPIError(404, "Model "+id+" is not available on any configured upstream.", nil)
			},
			UnsupportedModelError: func(id string) core.OperationResult {
				return common.LocalAPIError(400, "Model "+id+" does not support the /audio/speech endpoint.", nil)
			},
		}),
		common.RunFailoverStage, common.NewRetainAttemptStage(speechOp),
		common.NewRecordMeteringStage(speechOp, common.RecordMeteringOptions{
			Operation: "audio_speech", IsInBandError: speechInBandError,
			IsFirstOutputToken: func(v any) bool {
				item := v.(openaiaudio.SpeechItem)
				return len(item.Bytes) != 0 || openaiaudio.IsSpeechDelta(item.Event)
			},
			Usage: common.MeteringUsageOptions{CreateStreamAccumulator: func(c common.MeteringStreamUsageContext) (common.StreamUsageAccumulator, error) {
				return &speechUsage{entry: common.RequestOnlyUsageEntry(c.Identity)}, nil
			}},
		}),
		common.NewDispatchUpstreamStage(speechOp, common.DispatchUpstreamOptions{UnsupportedUpstreamError: common.OpenAIUnsupportedUpstreamError(speechOp)}),
	},
}), common.RenderOpenAIHostError)
