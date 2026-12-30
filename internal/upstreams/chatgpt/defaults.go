package chatgpt

import j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

var DefaultOptions = j.NewObject(
	j.M("vendorDialect", "standard"),
	j.M("usageCachedTokensAccounting", "auto"),
	j.M("stripPromptCacheKey", false), j.M("onClientDisconnect", "cancel"),
	j.M("instructionRole", "developer"),
	j.M("inlineSystem", "keep"),
	j.M("emptyToolsToolChoiceNone", false),
	j.M("openaiChatCompletionsCustomTools", "native"),
	j.M("openaiResponsesCompaction", "shim"),
	j.M("openaiResponsesWebSearch", "native"),
	j.M("openaiResponsesImageGeneration", "shim"),
	j.M("openaiResponsesCollaboration", "shim"),
	j.M("openaiResponsesCustomTools", "native"),
	j.M("openaiResponsesAgentMessages", "native"),
	j.M("openaiResponsesStandaloneToolOutput", "native"),
	j.M("openaiResponsesNullUnresolvedFunctionCallNamespace", true),
	j.M("openaiResponsesStore", "force-false"),
	j.M("openaiResponsesPersistentEffort", j.NewObject(j.M("preset", "off"))),
	j.M("anthropicMessagesWebSearch", "native"),
	j.M("anthropicMessagesStripBillingAttribution", true),
	j.M("geminiGenerateContentWebSearch", "native"),
	j.M("geminiGenerateContentUrlContext", "native"),
)
