package custom

import (
	"cmp"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiaudio"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/rerank"
	decide "github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
	rank "github.com/XiaoMengXinX/Floway-Go/internal/translate/rerank"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

var operations = []core.ProtocolOp{
	core.AlphaSearch, core.OpenAICompletions, core.OpenAIChatCompletions, core.OpenAIResponses, core.OpenAIResponsesInputTokens,
	core.AnthropicMessages, core.AnthropicMessagesCountTokens, core.GeminiGenerateContent, core.GeminiGenerateContentCountTokens,
	core.OpenAIEmbeddings, core.OpenAIImagesGenerations, core.OpenAIImagesEdits, core.OpenAIAudioSpeech, core.OpenAIAudioTranscriptions, core.Rerank, core.Decision,
}

func buildHTTPRequest(op core.ProtocolOp, in core.BuildInput) (core.HTTPRequest, error) {
	config, err := ParseConfigFromSnapshot(in.Upstream)
	if err != nil {
		return core.HTTPRequest{}, err
	}
	id := in.Model.Field("upstreamModelId").(string)
	style := "bearer"
	var path string
	body := common.HTTPRequestBody{Kind: common.BodyJSON}
	switch op {
	case core.OpenAIImagesEdits:
		path = PathOverrideFor(config, "/images/edits")
		body = openaiimages.EditsBody(in.Payload.(*openaiimages.EditsRequest), id)
	case core.OpenAIAudioTranscriptions:
		path = PathOverrideFor(config, "/audio/transcriptions")
		body = in.Payload.(*openaiaudio.TranscriptionRequest).ModelFieldBody(id)
	case core.Rerank:
		target, e := shared.RequireRerankTarget(in.Model)
		if e != nil {
			return core.HTTPRequest{}, e
		}
		path = cmp.Or(target.Path, rerank.DefaultPaths[target.Protocol])
		body.Value, err = rank.SerializeRequest(target.Protocol, id, in.Payload.(*rank.Request))
	case core.Decision:
		target, e := shared.RequireDecisionTarget(in.Model)
		if e != nil {
			return core.HTTPRequest{}, e
		}
		path = cmp.Or(target.Path, decision.DefaultPaths[target.Protocol])
		if target.Protocol == decision.GeminiDecisions {
			style = "x-goog-api-key"
		}
		body.Value, err = decide.SerializeRequest(target.Protocol, id, in.Payload.(*decide.Request))
	case core.GeminiGenerateContent, core.GeminiGenerateContentCountTokens:
		style = "x-goog-api-key"
		action := "streamGenerateContent"
		body.Value = in.Payload
		if op == core.GeminiGenerateContentCountTokens {
			action = "countTokens"
			payload := in.Payload.(*jsonx.Object).ShallowCopy()
			payload.Set("model", "models/"+id)
			body.Value = jsonx.NewObject(jsonx.M("generateContentRequest", payload))
		}
		path, err = GeminiGenerateContentPath(config, id, action)
	default:
		payload := in.Payload.(*jsonx.Object)
		if in.Action == core.ActionCompact {
			payload = openairesponses.CompactPayload(payload)
		}
		value := payload.ShallowCopy()
		switch op {
		case core.AlphaSearch:
			path = PathOverrideFor(config, "/alpha/search")
		case core.OpenAICompletions:
			path = PathOverrideFor(config, "/completions")
		case core.OpenAIChatCompletions:
			path = PathOverrideFor(config, "/chat/completions")
			value.Set("stream", true)
		case core.OpenAIResponses:
			if in.Action == core.ActionCompact {
				path = DerivedPathFor(config, "/responses", "/compact")
			} else {
				path = PathOverrideFor(config, "/responses")
				value.Set("stream", true)
			}
		case core.OpenAIResponsesInputTokens:
			path = DerivedPathFor(config, "/responses", "/input_tokens")
		case core.AnthropicMessages:
			style = "x-api-key"
			path = PathOverrideFor(config, "/messages")
			value.Set("stream", true)
		case core.AnthropicMessagesCountTokens:
			style = "x-api-key"
			path = DerivedPathFor(config, "/messages", "/count_tokens")
		case core.OpenAIAudioSpeech:
			path = PathOverrideFor(config, "/audio/speech")
		case core.OpenAIEmbeddings:
			path = PathOverrideFor(config, "/embeddings")
		case core.OpenAIImagesGenerations:
			path = PathOverrideFor(config, "/images/generations")
		}
		value.Set("model", id)
		body.Value = value
	}
	if err != nil {
		return core.HTTPRequest{}, err
	}
	base, _ := config.String("baseUrl")
	return core.HTTPRequest{Method: "POST", URL: shared.JoinBaseAndPath(base, path), Headers: ApplyProtocolHeaders(config, style, in.Headers, body.Kind), Body: body}, nil
}

func responsesURL(config *jsonx.Object) string {
	return shared.JoinBaseAndPath(config.Field("baseUrl").(string), PathOverrideFor(config, "/responses"))
}

func responsesBranch(http pipeline.PipelineDef) *pipeline.BoundBranch {
	session := core.NewResponsesSessionBranch(core.ResponsesSessionOptions{
		Name: "custom:openai-responses:manage-session",
		RetentionSeconds: func(in core.SessionInput) (float64, error) {
			options, _ := in.Model.Object("options")
			if options.Field("openaiResponsesStore") == "force-false" {
				return 0, nil
			}
			config, err := ParseConfigFromSnapshot(in.Upstream)
			if err != nil {
				return 0, err
			}
			seconds, _ := config.Number("openaiResponsesRetentionSeconds")
			return seconds.Float64(), nil
		},
		ScopeKey: func(in core.SessionInput) (string, error) {
			config, err := ParseConfigFromSnapshot(in.Upstream)
			if err != nil {
				return "", err
			}
			encoded, err := jsonx.Encode(jsonx.NewArray(responsesURL(config), config.Field("apiKey")))
			return string(encoded), err
		},
		WebSocketEnabled: func(in core.SessionInput) (bool, error) {
			config, err := ParseConfigFromSnapshot(in.Upstream)
			if err != nil {
				return false, err
			}
			return config.Field("openaiResponsesWebSocket") == true, nil
		},
	})
	http.Request = core.UpstreamOpenAIResponsesRequest.With(core.OutboundHTTPHeaders.Required())
	ws := http
	ws.Name += ":ws"
	ws.Request = ws.Request.With(core.OutboundWSConnectionKey.Required())
	ws.Stages = []pipeline.Stage{core.NewSendResponsesWebSocketStage(core.SendResponsesWebSocketOptions{
		Name: "custom:openai-responses:send-ws", SupportsGracefulInterrupt: true,
		Build: func(in core.BuildInput) (core.WebSocketMessage, error) {
			config, err := ParseConfigFromSnapshot(in.Upstream)
			if err != nil {
				return core.WebSocketMessage{}, err
			}
			url, err := core.ToWebSocketURL(responsesURL(config))
			if err != nil {
				return core.WebSocketMessage{}, err
			}
			return core.WebSocketMessage{URL: url, Headers: ApplyProtocolHeaders(config, "bearer", in.Headers, common.BodyNone),
				Message: openairesponses.WebSocketBody(in.Payload.(*jsonx.Object), in.Model.Field("upstreamModelId").(string))}, nil
		},
	})}
	http.Name += ":http"
	return session.MustBind(pipeline.Targets{{Key: core.SessionEdgeWS, Pipeline: pipeline.MustCompose(ws)}, {Key: core.SessionEdgeHTTP, Pipeline: pipeline.MustCompose(http)}})
}

var Pipelines = func() map[core.ProtocolOp]*pipeline.Pipeline {
	result := make(map[core.ProtocolOp]*pipeline.Pipeline, len(operations))
	for _, op := range operations {
		name := "custom:" + op.Slug()
		def := pipeline.PipelineDef{Name: name, Spaces: []*pipeline.Space{core.UpstreamSpace, op.Space()}, Request: core.UpstreamRequest, Response: core.OperationResponseSpec}
		build := core.NewBuildHTTPRequestStage(op, core.BuildHTTPRequestOptions{Name: name + ":build-http-request", Build: func(in core.BuildInput) (core.HTTPRequest, error) { return buildHTTPRequest(op, in) }})
		def.Stages = []pipeline.Stage{FilterInboundHeadersStage}
		switch op {
		case core.AnthropicMessages, core.AnthropicMessagesCountTokens:
			def.Request = core.UpstreamAnthropicRequest
			def.Stages = []pipeline.Stage{AnthropicMessagesFilterInboundHeadersStage, core.AttachAnthropicBetaHeaderStage, customClaudeCodeProfileStage(op == core.AnthropicMessagesCountTokens)}
		case core.GeminiGenerateContent, core.GeminiGenerateContentCountTokens:
			def.Stages = append(def.Stages, NormalizeGeminiModelStage)
		}
		if op == core.OpenAIResponses {
			def.Request = core.UpstreamOpenAIResponsesRequest
			def.Stages = []pipeline.Stage{build, core.NewDecodeOpenAIResponsesStage(core.DecodeOpenAIResponsesOptions{}), core.ReadHTTPResponseStageFor(op), core.SendHTTPStage}
			def.Stages = []pipeline.Stage{FilterInboundHeadersStage, responsesBranch(def)}
		} else {
			def.Stages = append(def.Stages, build, core.NewDecodeProtocolResponseStage(op, core.DecodeResponseOptions{}), core.ReadHTTPResponseStageFor(op), core.SendHTTPStage)
		}
		def.Request = def.Request.With(core.InboundHTTPHeaders.Required())
		result[op] = pipeline.MustCompose(def)
	}
	return result
}()
