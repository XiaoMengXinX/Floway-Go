package kimicode

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	c "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

var DefaultOptions = j.NewObject(
	j.M("usageCachedTokensAccounting", "auto"), j.M("usageReasoningTokensAccounting", "auto"),
	j.M("stripPromptCacheKey", false), j.M("forceBreakPrefixCache", false),
	j.M("onClientDisconnect", "cancel"),
	j.M("instructionRole", "preserve"), j.M("inlineSystem", "keep"), j.M("mergeConsecutiveSameRole", false),
	j.M("emptyToolsToolChoiceNone", false),
	j.M("minMaxTokens", j.Int(0)),
	j.M("budgetToEffortThresholds", j.NewObject(j.M("lowMax", j.Int(2048)), j.M("mediumMax", j.Int(8192)), j.M("highMax", j.Int(32768)))),
	j.M("openaiChatCompletionsTargetProtocol", "auto"),
	j.M("openaiChatCompletionsMaxTokensParam", "max_completion_tokens"),
	j.M("openaiChatCompletionsDisableThinkingStyle", "effort-none"),
	j.M("openaiChatCompletionsContinuousUsageStats", false),
	j.M("openaiChatCompletionsJsonSchemaFallback", "native"),
	j.M("openaiChatCompletionsStrictFieldWhitelist", "none"),
	j.M("openaiChatCompletionsToolResultMedia", "hoist-to-user"),
	j.M("openaiChatCompletionsCustomTools", "shim"), j.M("openaiResponsesTargetProtocol", "auto"),
	j.M("openaiResponsesDisableThinkingStyle", "effort-none"),
	j.M("openaiResponsesCompaction", "shim"),
	j.M("openaiResponsesWebSearch", "shim"), j.M("openaiResponsesImageGeneration", "shim"),
	j.M("openaiResponsesCollaboration", "shim"), j.M("openaiResponsesCustomTools", "shim"),
	j.M("openaiResponsesAgentMessages", "shim"), j.M("openaiResponsesStandaloneToolOutput", "shim"),
	j.M("openaiResponsesNullUnresolvedFunctionCallNamespace", true), j.M("openaiResponsesStore", "preserve"),
	j.M("openaiResponsesPersistentEffort", j.NewObject(j.M("preset", "off"))),
	j.M("anthropicMessagesTargetProtocol", "auto"),
	j.M("anthropicMessagesWebSearch", "shim"), j.M("anthropicMessagesSafeguards", "shim"), j.M("anthropicMessagesStripBillingAttribution", true),
	j.M("anthropicMessagesFallbackMaxTokens", j.NewObject(j.M("preset", "auto"))),
	j.M("geminiGenerateContentTargetProtocol", "auto"),
	j.M("geminiGenerateContentWebSearch", "shim"), j.M("geminiGenerateContentUrlContext", "shim"),
	j.M("geminiGenerateContentMissingThoughtSignature", "skip-sentinel"),
)
var Pipelines = newPipelines()

func newPipelines() map[c.ProtocolOp]*p.Pipeline {
	result := map[c.ProtocolOp]*p.Pipeline{}
	for _, op := range []c.ProtocolOp{c.OpenAIChatCompletions, c.OpenAIResponses, c.AnthropicMessages, c.AnthropicMessagesCountTokens} {
		name := Kind + ":" + op.Slug()
		request := c.UpstreamRequest
		var stages []p.Stage
		switch op {
		case c.OpenAIChatCompletions:
			stages = append(stages, SelectOpenAIModelStage, MapChatStreamStage)
		case c.OpenAIResponses:
			stages = append(stages, RejectCompactStage, SelectOpenAIModelStage, MapResponsesStreamStage)
		case c.AnthropicMessages:
			stages = append(stages, SelectAnthropicModelStage, MapMessagesStreamStage)
		case c.AnthropicMessagesCountTokens:
			stages = append(stages, SelectAnthropicModelStage)
		}
		build := c.NewBuildHTTPRequestStage(op, c.BuildHTTPRequestOptions{
			Name:  name + ":build-http-request",
			Build: func(in c.BuildInput) (c.HTTPRequest, error) { return buildHTTPRequest(op, in) },
		})
		stages = append(stages, build)
		if op == c.AnthropicMessages || op == c.AnthropicMessagesCountTokens {
			request = c.UpstreamAnthropicRequest
			stages = append(stages, c.AttachAnthropicBetaHeaderStage)
		}
		if op != c.AnthropicMessagesCountTokens {
			stages = append(stages, ArmProbesStage)
		}
		if op == c.OpenAIResponses {
			request = c.UpstreamOpenAIResponsesRequest
			stages = append(stages, c.NewDecodeOpenAIResponsesStage(c.DecodeOpenAIResponsesOptions{}))
		} else {
			stages = append(stages, c.NewDecodeProtocolResponseStage(op, c.DecodeResponseOptions{}))
		}
		stages = append(stages, c.ReadHTTPResponseStageFor(op), c.SendHTTPStage)
		result[op] = p.MustCompose(p.PipelineDef{
			Name:     name,
			Spaces:   []*p.Space{c.UpstreamSpace, op.Space()},
			Request:  request.With(c.InboundHTTPHeaders.Optional()),
			Response: c.OperationResponseSpec,
			Stages:   stages,
		})
	}
	return result
}

var Registration = &c.Registration{
	Kind: Kind, CatalogMode: s.RemoteCatalog, DefaultOptions: DefaultOptions, Pipelines: Pipelines,
	GetModels: GetModels, RunScheduledTask: RunScheduledTask,
}
