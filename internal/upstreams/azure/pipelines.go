package azure

import (
	"cmp"
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiaudio"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	translate "github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const (
	anthropicVersion          = "2023-06-01"
	imagesQuery               = "api-version=preview"
	responsesRetentionSeconds = 30 * 24 * 60 * 60
)

func OpenAIHeaders(config *jsonx.Object, kind common.BodyKind) pipeline.Headers {
	h := pipeline.Headers{pipeline.Hidden("api-key", pipeline.NewSecret(config.Field("apiKey").(string)))}
	if kind == common.BodyJSON {
		h = append(h, pipeline.Plain("content-type", "application/json"))
	}
	return h
}

func AnthropicHeaders(config *jsonx.Object) pipeline.Headers {
	return pipeline.Headers{pipeline.Hidden("x-api-key", pipeline.NewSecret(config.Field("apiKey").(string))),
		pipeline.Plain("anthropic-version", anthropicVersion), pipeline.Plain("content-type", "application/json")}
}

var paths = map[core.ProtocolOp]string{
	core.OpenAICompletions: "/completions", core.OpenAIChatCompletions: "/chat/completions", core.OpenAIResponses: "/responses",
	core.AnthropicMessages: "/v1/messages", core.AnthropicMessagesCountTokens: "/v1/messages/count_tokens",
	core.OpenAIEmbeddings: "/embeddings", core.OpenAIImagesGenerations: "/images/generations", core.OpenAIImagesEdits: "/images/edits",
	core.OpenAIAudioTranscriptions: "", core.OpenAIAudioSpeech: "/audio/speech", core.Decision: "",
}

func buildHTTPRequest(op core.ProtocolOp, in core.BuildInput) (core.HTTPRequest, error) {
	config, err := ParseConfigFromSnapshot(in.Upstream)
	if err != nil {
		return core.HTTPRequest{}, err
	}
	endpoint := config.Field("endpoint").(string)
	model := in.Model.Field("upstreamModelId").(string)
	path := paths[op]
	req := core.HTTPRequest{Method: "POST", Body: common.HTTPRequestBody{Kind: common.BodyJSON}}
	switch op {
	case core.Decision:
		target, err := shared.RequireDecisionTarget(in.Model)
		if err != nil {
			return req, err
		}
		base, err := ResourceRootURL(endpoint)
		if err != nil {
			return req, err
		}
		req.URL = shared.JoinBaseAndPath(base, cmp.Or(target.Path, decision.DefaultPaths[target.Protocol]))
		body, err := translate.SerializeRequest(target.Protocol, model, in.Payload.(*translate.Request))
		if err != nil {
			return req, err
		}
		req.Body.Value = body
	case core.OpenAIAudioTranscriptions:
		req.URL, err = DeploymentScopedOpenAIAudioTranscriptionURL(endpoint, model)
		req.Body = in.Payload.(*openaiaudio.TranscriptionRequest).ModelPathBody()
	default:
		query := ""
		if op == core.OpenAIImagesEdits || op == core.OpenAIImagesGenerations {
			query = imagesQuery
		}
		if op == core.OpenAIImagesEdits {
			req.Body = openaiimages.EditsBody(in.Payload.(*openaiimages.EditsRequest), model)
		} else {
			payload := in.Payload.(*jsonx.Object)
			if in.Action == core.ActionCompact {
				path += "/compact"
				payload = openairesponses.CompactPayload(payload)
			}
			body := payload.ShallowCopy()
			if op == core.OpenAIChatCompletions || op == core.AnthropicMessages || op == core.OpenAIResponses && in.Action != core.ActionCompact {
				body.Set("stream", true)
			}
			body.Set("model", model)
			req.Body.Value = body
		}
		if op == core.AnthropicMessages || op == core.AnthropicMessagesCountTokens {
			base, err := AnthropicBaseURL(endpoint)
			if err != nil {
				return req, err
			}
			req.URL = base + path
			req.Headers = AnthropicHeaders(config)
			return req, nil
		}
		req.URL, err = OpenAIV1URL(endpoint, path, query)
	}
	req.Headers = OpenAIHeaders(config, req.Body.Kind)
	return req, err
}

var normalizeResponsesPayload = pipeline.MustStep(pipeline.StepDef{
	Name:    "azure:openai-responses:normalize-payload",
	Request: pipeline.Edge{Needs: pipeline.Spec{core.Payload.Required()}, Provides: pipeline.Spec{core.Payload.Required()}},
	Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
		payload, err := openairesponses.FillEmptyNamespaceDescriptions(core.ObjectPayload.Get(req))
		if err != nil {
			return pipeline.Record{}, err
		}
		return scope.Next(req.With(core.ObjectPayload.Of(payload))).Wait()
	},
})

func responsesURL(config *jsonx.Object) (string, error) {
	return OpenAIV1URL(config.Field("endpoint").(string), "/responses", "")
}

func responsesBranch(http pipeline.PipelineDef) *pipeline.BoundBranch {
	session := core.NewResponsesSessionBranch(core.ResponsesSessionOptions{
		Name: "azure:openai-responses:manage-session",
		RetentionSeconds: func(in core.SessionInput) (float64, error) {
			options, _ := in.Model.Object("options")
			if options.Field("openaiResponsesStore") == "force-false" {
				return 0, nil
			}
			return responsesRetentionSeconds, nil
		},
		ScopeKey: func(in core.SessionInput) (string, error) {
			config, err := ParseConfigFromSnapshot(in.Upstream)
			if err != nil {
				return "", err
			}
			return responsesURL(config)
		},
		WebSocketEnabled: func(core.SessionInput) (bool, error) { return true, nil },
	})
	ws := http
	ws.Name += ":ws"
	ws.Request = ws.Request.With(core.OutboundWSConnectionKey.Required())
	ws.Stages = []pipeline.Stage{core.NewSendResponsesWebSocketStage(core.SendResponsesWebSocketOptions{
		Name: "azure:openai-responses:send-ws", Build: func(in core.BuildInput) (core.WebSocketMessage, error) {
			config, err := ParseConfigFromSnapshot(in.Upstream)
			if err != nil {
				return core.WebSocketMessage{}, err
			}
			endpoint, err := responsesURL(config)
			if err != nil {
				return core.WebSocketMessage{}, err
			}
			url, err := core.ToWebSocketURL(endpoint)
			if err != nil {
				return core.WebSocketMessage{}, err
			}
			return core.WebSocketMessage{URL: url, Headers: OpenAIHeaders(config, common.BodyNone), Message: openairesponses.WebSocketBody(in.Payload.(*jsonx.Object), in.Model.Field("upstreamModelId").(string))}, nil
		},
	})}
	http.Name += ":http"
	return session.MustBind(pipeline.Targets{{Key: core.SessionEdgeWS, Pipeline: pipeline.MustCompose(ws)}, {Key: core.SessionEdgeHTTP, Pipeline: pipeline.MustCompose(http)}})
}

var Pipelines = func() map[core.ProtocolOp]*pipeline.Pipeline {
	result := make(map[core.ProtocolOp]*pipeline.Pipeline, len(paths))
	for op := range paths {
		name := "azure:" + op.Slug()
		def := pipeline.PipelineDef{Name: name, Spaces: []*pipeline.Space{core.UpstreamSpace, op.Space()}, Request: core.UpstreamRequest, Response: core.OperationResponseSpec}
		build := core.NewBuildHTTPRequestStage(op, core.BuildHTTPRequestOptions{Name: name + ":build-http-request", Build: func(in core.BuildInput) (core.HTTPRequest, error) { return buildHTTPRequest(op, in) }})
		def.Stages = []pipeline.Stage{build}
		if op == core.AnthropicMessages || op == core.AnthropicMessagesCountTokens {
			def.Request = core.UpstreamAnthropicRequest
			def.Stages = append(def.Stages, core.AttachAnthropicBetaHeaderStage)
		}
		if op == core.OpenAIResponses {
			def.Request = core.UpstreamOpenAIResponsesRequest
			def.Stages = append(def.Stages, core.NewDecodeOpenAIResponsesStage(core.DecodeOpenAIResponsesOptions{}), core.ReadHTTPResponseStageFor(op), core.SendHTTPStage)
			def.Stages = []pipeline.Stage{normalizeResponsesPayload, responsesBranch(def)}
		} else {
			def.Stages = append(def.Stages, core.NewDecodeProtocolResponseStage(op, core.DecodeResponseOptions{}), core.ReadHTTPResponseStageFor(op), core.SendHTTPStage)
		}
		def.Request = def.Request.With(core.InboundHTTPHeaders.Optional())
		result[op] = pipeline.MustCompose(def)
	}
	return result
}()
