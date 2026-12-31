package vertex

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	vertexshared "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/vertex/shared"
)

const anthropicVersion = "vertex-2023-10-16"

var jsonHeaders = pipeline.Headers{pipeline.Plain("content-type", "application/json")}

func openAIModelField(id string) string {
	if vertexshared.SplitModelID(id).HasPublisher {
		return id
	}
	return "google/" + id
}

func stripModelField(payload *jsonx.Object) *jsonx.Object {
	body := payload.ShallowCopy()
	body.Delete("model")
	body.Delete("__proto__")
	return body
}

func buildHTTPRequest(op core.ProtocolOp, in core.BuildInput) (core.HTTPRequest, error) {
	parsed, err := ParseUpstreamSnapshot(in.Upstream)
	if err != nil {
		return core.HTTPRequest{}, err
	}
	config := parsed.Config
	id := in.Model.Field("upstreamModelId").(string)
	req := core.HTTPRequest{Method: "POST", Headers: jsonHeaders, Body: common.HTTPRequestBody{Kind: common.BodyJSON}}
	if op == core.Decision {
		target, err := shared.RequireDecisionTarget(in.Model)
		if err != nil {
			return req, err
		}
		req.URL = DecisionsURL(config)
		req.Body.Value, err = decision.SerializeRequest(target.Protocol, id, in.Payload.(*decision.Request))
		return req, err
	}
	payload := in.Payload.(*jsonx.Object)
	var body *jsonx.Object
	switch op {
	case core.OpenAIChatCompletions:
		req.URL = OpenAIChatCompletionsURL(config)
		body = payload.ShallowCopy()
		body.Set("stream", true)
		body.Set("model", openAIModelField(id))
	case core.AnthropicMessages, core.AnthropicMessagesCountTokens:
		model, e := vertexshared.AssertAnthropicPublisher(id)
		if e != nil {
			return req, e
		}
		if op == core.AnthropicMessages {
			req.URL, err = AnthropicMessagesURL(config, model)
			body = stripModelField(payload)
			body.Set("anthropic_version", anthropicVersion)
			body.Set("stream", true)
		} else {
			req.URL = AnthropicCountTokensURL(config)
			body = payload.ShallowCopy()
			body.Set("anthropic_version", anthropicVersion)
			body.Set("model", model)
		}
	case core.GeminiGenerateContent:
		req.URL, err = GeminiURL(config, id, "streamGenerateContent")
		body = payload
	case core.GeminiGenerateContentCountTokens:
		req.URL, err = GeminiURL(config, id, "countTokens")
		body = jsonx.NewObject()
		for _, key := range []string{"contents", "systemInstruction", "tools", "generationConfig"} {
			body.Set(key, payload.Field(key))
		}
	}
	req.Body.Value = body
	return req, err
}

var Pipelines = func() map[core.ProtocolOp]*pipeline.Pipeline {
	pipelines := make(map[core.ProtocolOp]*pipeline.Pipeline)
	for _, op := range []core.ProtocolOp{
		core.OpenAIChatCompletions, core.AnthropicMessages, core.AnthropicMessagesCountTokens,
		core.GeminiGenerateContent, core.GeminiGenerateContentCountTokens, core.Decision,
	} {
		name := "vertex:" + op.Slug()
		build := core.NewBuildHTTPRequestStage(op, core.BuildHTTPRequestOptions{
			Name: name + ":build-http-request", Build: func(in core.BuildInput) (core.HTTPRequest, error) { return buildHTTPRequest(op, in) },
		})
		request := core.UpstreamRequest
		stages := []pipeline.Stage{build}
		if op == core.AnthropicMessages || op == core.AnthropicMessagesCountTokens {
			request = core.UpstreamAnthropicRequest
			stages = append(stages, core.AttachAnthropicBetaHeaderStage)
		}
		stages = append(stages, AuthenticateRequestStage, core.NewDecodeProtocolResponseStage(op, core.DecodeResponseOptions{}), core.ReadHTTPResponseStageFor(op), core.SendHTTPStage)
		pipelines[op] = pipeline.MustCompose(pipeline.PipelineDef{
			Name: name, Spaces: []*pipeline.Space{core.UpstreamSpace, op.Space()},
			Request: request.With(core.InboundHTTPHeaders.Optional()), Response: core.OperationResponseSpec, Stages: stages,
		})
	}
	return pipelines
}()
