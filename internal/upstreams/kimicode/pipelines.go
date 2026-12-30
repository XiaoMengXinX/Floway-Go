package kimicode

import (
	"context"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaichatcompletions"
	c "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func invalidRequest(message string, anthropic bool) p.Record {
	body := j.NewObject()
	if anthropic {
		body.Set("type", "error")
	}
	body.Set("error", j.NewObject(j.M("type", "invalid_request_error"), j.M("message", message)))
	return p.NewRecord(c.Response.Of(c.ProtocolErrorResult(400, body, nil)))
}

var rejectCompactDef = p.StepDef{
	Name:    Kind + ":openai-responses:reject-compact",
	Request: p.Edge{Needs: p.Spec{c.Action.Required()}}, ShortCircuit: p.Spec{c.Response.Required()},
	Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		if c.Action.Get(req) == c.ActionCompact {
			return invalidRequest("Upstream kind 'kimi-code' does not support native OpenAI Responses compaction.", false), nil
		}
		return scope.Next(req).Wait()
	},
}

func selectModelDef(anthropic bool) p.StepDef {
	name, field, selectLane := "openai", "service_tier", SelectOpenAIModel
	if anthropic {
		name, field, selectLane = "anthropic", "speed", SelectMessagesModel
	}
	return p.StepDef{
		Name:         Kind + ":select-" + name + "-model",
		Request:      p.Edge{Needs: p.Spec{c.RequestModel.Required(), c.Payload.Required()}, Provides: p.Spec{c.RequestModel.Required()}},
		ShortCircuit: p.Spec{c.Response.Required()},
		Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
			m := c.RequestModel.Get(req)
			choice, err := selectLane(m, c.ObjectPayload.Get(req).Field(field))
			if err != nil {
				return invalidRequest(err.Error(), anthropic), nil
			}
			copy := m.ShallowCopy()
			copy.Set("upstreamModelId", choice.ModelID)
			return scope.Next(req.With(c.RequestModel.Of(copy))).Wait()
		},
	}
}

func wireServiceTier(m s.Model, tier any) string {
	t, _ := tier.(string)
	if !common.IsFastServiceTier(t) {
		return ""
	}
	data, _ := m.Object("upstreamData")
	if data.Field("fastModelId") == m.Field("upstreamModelId") {
		return common.FastServiceTier
	}
	return "default"
}

func messagesWireBody(body *j.Object) {
	if speed := body.Field("speed"); speed == "fast" || speed == "standard" {
		body.Delete("speed")
	}
}

func jsonHeaders(config *j.Object) p.Headers {
	key, _ := config.String("apiKey")
	return p.Headers{p.Hidden("authorization", p.NewSecret("Bearer "+key)), p.Plain("content-type", "application/json")}
}

var paths = map[c.ProtocolOp]string{c.OpenAIChatCompletions: "/chat/completions", c.OpenAIResponses: "/responses", c.AnthropicMessages: "/messages", c.AnthropicMessagesCountTokens: "/messages/count_tokens"}

func buildHTTPRequest(op c.ProtocolOp, in c.BuildInput) (c.HTTPRequest, error) {
	config, err := ConfigFromSnapshot(in.Upstream)
	if err != nil {
		return c.HTTPRequest{}, err
	}
	payload := in.Payload.(*j.Object).ShallowCopy()
	if op == c.AnthropicMessages || op == c.AnthropicMessagesCountTokens {
		messagesWireBody(payload)
	} else if tier := wireServiceTier(in.Model, payload.Field("service_tier")); tier != "" {
		payload.Set("service_tier", tier)
	}
	payload.Set("model", in.Model.Field("upstreamModelId"))
	if op != c.AnthropicMessagesCountTokens {
		payload.Set("stream", true)
	}
	return c.HTTPRequest{URL: URL(config, paths[op]), Method: "POST", Headers: jsonHeaders(config), Body: common.HTTPRequestBody{Kind: common.BodyJSON, Value: payload}}, nil
}

func mapStreamResponse(result c.OperationResult, scope *p.StepScope, op c.ProtocolOp, marker string) (c.OperationResult, error) {
	if !result.OK() {
		return result, nil
	}
	stream, err := p.TransformStream(scope, result.Value.Body.(p.Stream[*j.Object]), func(event *j.Object, out *p.Emitter[*j.Object]) error {
		mapped, err := mappedEvent(op, event, marker)
		if err != nil {
			return err
		}
		out.Emit(mapped)
		return nil
	})
	if err != nil {
		return c.OperationResult{}, err
	}
	return c.OperationOK(result.Value.Head, stream), nil
}

func mappedEvent(op c.ProtocolOp, event *j.Object, marker string) (*j.Object, error) {
	switch op {
	case c.OpenAIChatCompletions:
		if openaichatcompletions.IsErrorEvent(event) {
			return event, nil
		}
		copy := event.ShallowCopy()
		copy.Set("service_tier", marker)
		return copy, nil
	case c.OpenAIResponses:
		if !event.Has("response") {
			return event, nil
		}
		response := copyProperties(event.Field("response"))
		response.Set("service_tier", marker)
		copy := event.ShallowCopy()
		copy.Set("response", response)
		return copy, nil
	default:
		if event.Field("type") != "message_start" {
			return event, nil
		}
		raw := event.Field("message")
		m, err := common.ReadableObject(raw, "usage")
		if err != nil {
			return nil, err
		}
		usage := copyProperties(m.Field("usage"))
		usage.Set("speed", marker)
		message := copyProperties(raw)
		message.Set("usage", usage)
		copy := event.ShallowCopy()
		copy.Set("message", message)
		return copy, nil
	}
}

func copyProperties(value j.Value) *j.Object {
	if object, ok := value.(*j.Object); ok {
		return object.ShallowCopy()
	}
	properties, _ := jsvalue.OwnProperties(value)
	return properties
}

func mapStreamDef(op c.ProtocolOp) p.StepDef {
	needs := p.Spec{c.RequestModel.Required(), c.Payload.Required()}
	if op == c.AnthropicMessages {
		needs = needs[1:]
	}
	return p.StepDef{Name: Kind + ":" + op.Slug() + ":map-stream",
		Request: p.Edge{Needs: needs}, Response: p.Edge{Needs: p.Spec{c.Response.Required()}, Provides: p.Spec{c.Response.Required()}},
		Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
			res, err := scope.Next(req).Wait()
			if err != nil {
				return p.Record{}, err
			}
			payload := c.ObjectPayload.Get(req)
			var marker string
			if op == c.AnthropicMessages {
				marker, _ = payload.String("speed")
				if marker != "standard" && marker != "fast" {
					return res, nil
				}
			} else {
				marker = wireServiceTier(c.RequestModel.Get(req), payload.Field("service_tier"))
				if marker == "" {
					return res, nil
				}
			}
			result, err := mapStreamResponse(c.Response.Get(res), scope, op, marker)
			return res.With(c.Response.Of(result)), err
		}}
}

var (
	RejectCompactStage        = p.MustStep(rejectCompactDef)
	SelectAnthropicModelStage = p.MustStep(selectModelDef(true))
	SelectOpenAIModelStage    = p.MustStep(selectModelDef(false))
	MapChatStreamStage        = p.MustStep(mapStreamDef(c.OpenAIChatCompletions))
	MapResponsesStreamStage   = p.MustStep(mapStreamDef(c.OpenAIResponses))
	MapMessagesStreamStage    = p.MustStep(mapStreamDef(c.AnthropicMessages))
)
