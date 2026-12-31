package ollama

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiaudio"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
	c "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func headers(config *j.Object, json bool) p.Headers {
	var result p.Headers
	if key, ok := config.String("apiKey"); ok {
		result = append(result, p.Hidden("authorization", p.NewSecret("Bearer "+key)))
	}
	if json {
		result = append(result, p.Plain("content-type", "application/json"))
	}
	return result
}

func renameOutputCap(body *j.Object) {
	if cap := body.Field("max_completion_tokens"); cap != j.Undefined && body.Field("max_tokens") == j.Undefined {
		body.Delete("max_completion_tokens")
		body.Set("max_tokens", cap)
	}
}

var paths = map[c.ProtocolOp]string{
	c.OpenAIChatCompletions: "/v1/chat/completions", c.OpenAIResponses: "/v1/responses", c.AnthropicMessages: "/v1/messages",
	c.AnthropicMessagesCountTokens: "/v1/messages/count_tokens", c.OpenAICompletions: "/v1/completions", c.OpenAIEmbeddings: "/v1/embeddings", c.OpenAIAudioTranscriptions: "/v1/audio/transcriptions", c.OpenAIAudioSpeech: "/v1/audio/speech",
}

func buildHTTPRequest(op c.ProtocolOp, in c.BuildInput) (c.HTTPRequest, error) {
	config, err := ConfigFromSnapshot(in.Upstream)
	if err != nil {
		return c.HTTPRequest{}, err
	}
	model, _ := in.Model.String("upstreamModelId")
	base, _ := config.String("baseUrl")
	path := paths[op]
	body := common.HTTPRequestBody{Kind: common.BodyJSON}
	switch op {
	case c.OpenAIAudioTranscriptions:
		body = in.Payload.(*openaiaudio.TranscriptionRequest).ModelFieldBody(model)
	case c.Decision:
		target, err := s.RequireDecisionTarget(in.Model)
		if err != nil {
			return c.HTTPRequest{}, err
		}
		path = target.Path
		if path == "" {
			path = protocol.DefaultPaths[target.Protocol]
		}
		body.Value, err = decision.SerializeRequest(target.Protocol, model, in.Payload.(*decision.Request))
		if err != nil {
			return c.HTTPRequest{}, err
		}
	default:
		payload := in.Payload.(*j.Object).ShallowCopy()
		if op == c.OpenAIChatCompletions {
			renameOutputCap(payload)
		}
		if op == c.OpenAIResponses && in.Action == c.ActionCompact {
			path += "/compact"
			payload = openairesponses.CompactPayload(payload)
		} else if op == c.OpenAIChatCompletions || op == c.OpenAIResponses || op == c.AnthropicMessages {
			payload.Set("stream", true)
		}
		payload.Set("model", model)
		body.Value = payload
	}
	return c.HTTPRequest{Method: "POST", URL: s.JoinBaseAndPath(base, path), Headers: headers(config, body.Kind == common.BodyJSON), Body: body}, nil
}
