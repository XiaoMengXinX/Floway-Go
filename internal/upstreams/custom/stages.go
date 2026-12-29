package custom

import (
	"context"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func ApplyProtocolHeaders(config *jsonx.Object, style string, base pipeline.Headers, kind common.BodyKind) pipeline.Headers {
	headers := make(pipeline.Headers, 0, len(base)+2)
	jsonBody := kind == common.BodyJSON
	contentType := pipeline.Plain("content-type", "application/json")
	placed := false
	for _, h := range base {
		switch strings.ToLower(h.Name) {
		case "authorization", "x-api-key", "x-goog-api-key":
			continue
		case "content-type":
			if jsonBody && !placed {
				headers = append(headers, contentType)
				placed = true
			}
		default:
			headers = append(headers, h)
		}
	}
	if key, _ := config.String("apiKey"); key != "" {
		name := style
		if style == "bearer" {
			name = "authorization"
			key = "Bearer " + key
		}
		headers = append(headers, pipeline.Hidden(name, pipeline.NewSecret(key)))
		if style == "x-api-key" && !headers.Has("anthropic-version") {
			headers = append(headers, pipeline.Plain("anthropic-version", AnthropicVersion))
		}
	}
	if jsonBody && !placed {
		headers = append(headers, contentType)
	}
	return headers
}

func filterInboundHeaders(config *jsonx.Object, inbound pipeline.Headers, anthropicMessages bool) (pipeline.Headers, error) {
	rules, _ := config.Array("ingressHeadersRules")
	var headers pipeline.Headers
	if anthropicMessages && config.Field("clientProfile") == "claude-code" {
		ruleKeys := map[string]bool{}
		for _, item := range rules.All() {
			name, _ := item.(*jsonx.Object).String("key")
			ruleKeys[strings.ToLower(name)] = true
		}
		for _, header := range inbound {
			lower := strings.ToLower(header.Name)
			if ruleKeys[lower] {
				continue
			}
			if !slices.ContainsFunc(core.ClaudeCodeInboundHeaders, func(matches core.HeaderMatcher) bool { return matches(lower) }) {
				continue
			}
			headers = append(headers, header)
		}
	}
	for _, item := range rules.All() {
		rule := item.(*jsonx.Object)
		name, _ := rule.String("key")
		key := strings.ToLower(name)
		if text, ok := rule.String("value"); ok {
			// Pipeline headers carry the Latin-1 bytes of the validated value.
			var raw strings.Builder
			for _, r := range text {
				raw.WriteByte(byte(r))
			}
			headers = append(headers, pipeline.Plain(key, raw.String()))
		} else {
			values, err := inbound.GetAll(key)
			if err != nil {
				return nil, err
			}
			for _, v := range values {
				headers = append(headers, pipeline.Plain(key, v))
			}
		}
	}
	return headers, nil
}

func filterInboundHeadersDef(anthropicMessages bool) pipeline.StepDef {
	return pipeline.StepDef{
		Name: "custom:filter-inbound-headers",
		Request: pipeline.Edge{
			Needs:    pipeline.Spec{core.Upstream.Required(), core.InboundHTTPHeaders.Required()},
			Provides: pipeline.Spec{core.OutboundHTTPHeaders.Required()},
			Consumes: pipeline.Keys{core.InboundHTTPHeaders},
		},
		Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
			config, err := ParseConfigFromSnapshot(core.Upstream.Get(req))
			if err != nil {
				return pipeline.Record{}, err
			}
			headers, err := filterInboundHeaders(config, core.InboundHTTPHeaders.Get(req), anthropicMessages)
			if err != nil {
				return pipeline.Record{}, err
			}
			return scope.Next(req.Without(core.InboundHTTPHeaders).With(core.OutboundHTTPHeaders.Of(headers))).Wait()
		},
	}
}

var FilterInboundHeadersStage = pipeline.MustStep(filterInboundHeadersDef(false))
var AnthropicMessagesFilterInboundHeadersStage = pipeline.MustStep(filterInboundHeadersDef(true))

var normalizeGeminiModelDef = pipeline.StepDef{
	Name:    "custom:normalize-gemini-model",
	Request: pipeline.Edge{Needs: pipeline.Spec{core.RequestModel.Required()}, Provides: pipeline.Spec{core.RequestModel.Required()}},
	Execute: func(_ context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
		model := core.RequestModel.Get(req)
		id, _ := model.String("upstreamModelId")
		normalized, err := GeminiModelIDOf(id)
		if err != nil {
			return pipeline.Record{}, err
		}
		if id != normalized {
			model = model.ShallowCopy()
			model.Set("upstreamModelId", normalized)
			req = req.With(core.RequestModel.Of(model))
		}
		return scope.Next(req).Wait()
	},
}

var NormalizeGeminiModelStage = pipeline.MustStep(normalizeGeminiModelDef)

func customClaudeCodeProfileStage(countTokens bool) *pipeline.Step {
	return pipeline.MustStep(claudeCodeProfileDef{countTokens: countTokens}.def())
}

type claudeCodeProfileDef struct{ countTokens bool }

func (s claudeCodeProfileDef) def() pipeline.StepDef {
	return pipeline.StepDef{
		Name: "custom:claude-code-profile",
		Request: pipeline.Edge{
			Needs:    pipeline.Spec{core.Upstream.Required(), core.RequestModel.Required(), core.Payload.Required(), core.AnthropicBeta.Required(), core.OutboundHTTPHeaders.Optional()},
			Provides: pipeline.Spec{core.Payload.Required(), core.OutboundHTTPHeaders.Required()},
		},
		Execute: func(ctx context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
			upstream := core.Upstream.Get(req)
			headers, ok := core.OutboundHTTPHeaders.Lookup(req)
			if !ok {
				headers = pipeline.Headers{}
			}
			config, err := ParseConfigFromSnapshot(upstream)
			if err != nil {
				return pipeline.Record{}, err
			}
			if config.Field("clientProfile") != "claude-code" {
				return scope.Next(req.With(core.OutboundHTTPHeaders.Of(headers))).Wait()
			}
			model := core.RequestModel.Get(req)
			payload, _ := core.ObjectPayload.Lookup(req)
			beta, _ := core.AnthropicBeta.Lookup(req)
			shaped, err := core.ShapeClaudeCodeRequest(ctx, core.ClaudeCodeProfileInput{
				UpstreamID: upstream.ID, Model: model, Payload: payload, Headers: headers,
				AnthropicBeta: beta, FileStore: core.ServicesOf(scope).FileStore, CountTokens: s.countTokens,
			})
			if err != nil {
				return pipeline.Record{}, err
			}
			return scope.Next(req.With(core.Payload.Of(shaped.Payload), core.OutboundHTTPHeaders.Of(shaped.Headers))).Wait()
		},
	}
}
