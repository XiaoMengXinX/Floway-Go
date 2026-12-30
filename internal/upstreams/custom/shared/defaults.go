package shared

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

var DefaultOptions = jsonx.NewObject(
	jsonx.M("vendorDialect", "standard"), jsonx.M("usageCachedTokensAccounting", "auto"),
	jsonx.M("stripPromptCacheKey", false), jsonx.M("onClientDisconnect", "cancel"), jsonx.M("instructionRole", "preserve"),
	jsonx.M("inlineSystem", "keep"), jsonx.M("emptyToolsToolChoiceNone", false),
	jsonx.M("openaiChatCompletionsCustomTools", "shim"), jsonx.M("openaiResponsesCompaction", "shim"),
	jsonx.M("openaiResponsesWebSearch", "shim"), jsonx.M("openaiResponsesImageGeneration", "shim"),
	jsonx.M("openaiResponsesCollaboration", "shim"), jsonx.M("openaiResponsesCustomTools", "shim"),
	jsonx.M("openaiResponsesAgentMessages", "native"), jsonx.M("openaiResponsesStandaloneToolOutput", "native"),
	jsonx.M("openaiResponsesNullUnresolvedFunctionCallNamespace", true), jsonx.M("openaiResponsesStore", "preserve"),
	jsonx.M("openaiResponsesPersistentEffort", jsonx.NewObject(jsonx.M("preset", "off"))),
	jsonx.M("anthropicMessagesWebSearch", "shim"), jsonx.M("anthropicMessagesStripBillingAttribution", true),
	jsonx.M("geminiGenerateContentWebSearch", "shim"), jsonx.M("geminiGenerateContentUrlContext", "shim"),
)

const OpenAIResponsesRetentionMaxSeconds = 315360000
