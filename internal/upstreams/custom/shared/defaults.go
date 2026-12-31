package shared

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

var DefaultOptions = jsonx.NewObject(
	jsonx.M("usageCachedTokensAccounting", "auto"),
	jsonx.M("usageReasoningTokensAccounting", "auto"),
	jsonx.M("stripPromptCacheKey", false), jsonx.M("forceBreakPrefixCache", false),
	jsonx.M("onClientDisconnect", "cancel"), jsonx.M("instructionRole", "preserve"),
	jsonx.M("inlineSystem", "keep"), jsonx.M("mergeConsecutiveSameRole", false),
	jsonx.M("emptyToolsToolChoiceNone", false),
	jsonx.M("minMaxTokens", jsonx.Int(0)),
	jsonx.M("budgetToEffortThresholds", jsonx.NewObject(jsonx.M("lowMax", jsonx.Int(2048)), jsonx.M("mediumMax", jsonx.Int(8192)), jsonx.M("highMax", jsonx.Int(32768)))),
	jsonx.M("openaiChatCompletionsTargetProtocol", "auto"),
	jsonx.M("openaiChatCompletionsMaxTokensParam", "max_completion_tokens"),
	jsonx.M("openaiChatCompletionsDisableThinkingStyle", "effort-none"),
	jsonx.M("openaiChatCompletionsContinuousUsageStats", false),
	jsonx.M("openaiChatCompletionsJsonSchemaFallback", "native"),
	jsonx.M("openaiChatCompletionsStrictFieldWhitelist", "none"),
	jsonx.M("openaiChatCompletionsToolResultMedia", "hoist-to-user"),
	jsonx.M("openaiChatCompletionsCustomTools", "shim"), jsonx.M("openaiResponsesTargetProtocol", "auto"),
	jsonx.M("openaiResponsesDisableThinkingStyle", "effort-none"),
	jsonx.M("openaiResponsesCompaction", "shim"),
	jsonx.M("openaiResponsesWebSearch", "shim"), jsonx.M("openaiResponsesImageGeneration", "shim"),
	jsonx.M("openaiResponsesCollaboration", "shim"), jsonx.M("openaiResponsesCustomTools", "shim"),
	jsonx.M("openaiResponsesAgentMessages", "native"), jsonx.M("openaiResponsesStandaloneToolOutput", "native"),
	jsonx.M("openaiResponsesNullUnresolvedFunctionCallNamespace", true), jsonx.M("openaiResponsesStore", "preserve"),
	jsonx.M("openaiResponsesPersistentEffort", jsonx.NewObject(jsonx.M("preset", "off"))),
	jsonx.M("anthropicMessagesTargetProtocol", "auto"),
	jsonx.M("anthropicMessagesWebSearch", "shim"), jsonx.M("anthropicMessagesSafeguards", "shim"), jsonx.M("anthropicMessagesStripBillingAttribution", true),
	jsonx.M("anthropicMessagesFallbackMaxTokens", jsonx.NewObject(jsonx.M("preset", "auto"))),
	jsonx.M("geminiGenerateContentTargetProtocol", "auto"),
	jsonx.M("geminiGenerateContentWebSearch", "shim"), jsonx.M("geminiGenerateContentUrlContext", "shim"),
	jsonx.M("geminiGenerateContentMissingThoughtSignature", "skip-sentinel"),
)

const OpenAIResponsesRetentionMaxSeconds = 315360000
