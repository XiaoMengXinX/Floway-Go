// Package protocols composes the chat translators for each source and upstream pair.
package protocols

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/openairesponses"
)

var (
	RouteOpenAIChatCompletionsViaOpenAIChatCompletions = composition.Compose(openaichatcompletions.Source, openaichatcompletions.Target)
	RouteAnthropicMessagesViaGeminiGenerateContent     = composition.Compose(anthropicmessages.Source, geminigeneratecontent.Target)
	RouteAnthropicMessagesViaOpenAIChatCompletions     = composition.Compose(anthropicmessages.SourceForChatCompletions, openaichatcompletions.Target)
	RouteAnthropicMessagesViaOpenAIResponses           = composition.Compose(anthropicmessages.Source, openairesponses.Target)
	RouteGeminiGenerateContentViaAnthropicMessages     = composition.Compose(geminigeneratecontent.Source, anthropicmessages.Target)
	RouteGeminiGenerateContentViaOpenAIChatCompletions = composition.Compose(geminigeneratecontent.Source, openaichatcompletions.Target)
	RouteGeminiGenerateContentViaOpenAIResponses       = composition.Compose(geminigeneratecontent.Source, openairesponses.Target)
	RouteOpenAIChatCompletionsViaAnthropicMessages     = composition.Compose(openaichatcompletions.Source, anthropicmessages.Target)
	RouteOpenAIChatCompletionsViaGeminiGenerateContent = composition.Compose(openaichatcompletions.Source, geminigeneratecontent.Target)
	RouteOpenAIChatCompletionsViaOpenAIResponses       = composition.Compose(openaichatcompletions.Source, openairesponses.Target)
	RouteOpenAIResponsesViaAnthropicMessages           = composition.Compose(openairesponses.Source, anthropicmessages.Target)
	RouteOpenAIResponsesViaGeminiGenerateContent       = composition.Compose(openairesponses.Source, geminigeneratecontent.Target)
	RouteOpenAIResponsesViaOpenAIChatCompletions       = composition.Compose(openairesponses.Source, openaichatcompletions.Target)
)
