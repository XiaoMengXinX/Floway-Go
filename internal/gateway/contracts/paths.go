package contracts

import (
	"slices"
	"strings"
)

// Route is an endpoint of the public API. A path may end with a parameter such
// as :model{.+}, which matches the rest of the path.
type Route struct {
	ID     string
	Method string
	Paths  []string
}

// PublicDataPlaneRoutes lists the endpoints of the public API.
var PublicDataPlaneRoutes = []Route{
	{"alphaSearch", "POST", []string{"/alpha/search", "/v1/alpha/search"}},
	{"openaiChatCompletions", "POST", []string{"/v1/chat/completions", "/chat/completions"}},
	{"openaiResponses", "POST", []string{"/v1/responses", "/responses"}},
	{"openaiResponsesCompact", "POST", []string{"/v1/responses/compact", "/responses/compact"}},
	{"openaiResponsesInputTokens", "POST", []string{"/v1/responses/input_tokens", "/responses/input_tokens"}},
	{"anthropicMessages", "POST", []string{"/v1/messages", "/messages"}},
	{"anthropicMessagesCountTokens", "POST", []string{"/v1/messages/count_tokens", "/messages/count_tokens"}},
	{"openaiResponsesWebSocket", "GET", []string{"/v1/responses", "/responses"}},
	{"geminiGenerateContentAction", "POST", []string{"/v1/models/:modelAction{.+}", "/v1beta/models/:modelAction{.+}"}},
	{"codexAlphaSearch", "POST", []string{"/azure-api.codex/alpha/search"}},
	{"codexOpenAIResponses", "POST", []string{"/azure-api.codex/responses"}},
	{"codexOpenAIResponsesCompact", "POST", []string{"/azure-api.codex/responses/compact"}},
	{"codexOpenAIResponsesWebSocket", "GET", []string{"/azure-api.codex/responses"}},
	{"codexOpenAIImagesGenerations", "POST", []string{"/azure-api.codex/images/generations"}},
	{"codexOpenAIImagesEdits", "POST", []string{"/azure-api.codex/images/edits"}},
	{"codexModels", "GET", []string{"/azure-api.codex/models"}},
	{"models", "GET", []string{"/v1/models", "/models", "/v1beta/models"}},
	{"geminiModel", "GET", []string{"/v1beta/models/:modelId{.+}", "/v1/models/:modelId{.+}"}},
	{"openaiEmbeddings", "POST", []string{"/v1/embeddings", "/embeddings"}},
	{"openaiCompletions", "POST", []string{"/v1/completions", "/completions"}},
	{"openaiImagesGenerations", "POST", []string{"/v1/images/generations", "/images/generations"}},
	{"openaiImagesEdits", "POST", []string{"/v1/images/edits", "/images/edits"}},
	{"openaiAudioSpeech", "POST", []string{"/v1/audio/speech", "/audio/speech"}},
	{"openaiAudioTranscriptions", "POST", []string{"/v1/audio/transcriptions"}},
	{"cohereV1Rerank", "POST", []string{"/v1/rerank"}},
	{"cohereV2Rerank", "POST", []string{"/v2/rerank"}},
	{"jinaV1Rerank", "POST", []string{"/jina/v1/rerank"}},
	{"voyageV1Rerank", "POST", []string{"/voyage/v1/rerank"}},
	{"typesafeSystemOne", "POST", []string{"/v1/systemone"}},
	{"openAiDecisions", "POST", []string{"/v1/decisions"}},
	{"geminiDecisions", "POST", []string{"/v1beta/decisions"}},
}

// GatewayPathPrefixes and GatewayExactPaths tell the paths of the gateway from
// those of the dashboard.
var GatewayPathPrefixes = []string{
	"/api/", "/auth/", "/v1/", "/v2/", "/v1beta/", "/jina/", "/voyage/", "/azure-api.codex/",
}

// GatewayExactPaths: see [GatewayPathPrefixes].
var GatewayExactPaths = []string{
	"/api", "/auth", "/favicon.ico", "/v1", "/v2", "/v1beta", "/jina", "/voyage", "/azure-api.codex",
	"/alpha/search", "/completions", "/chat/completions", "/responses", "/responses/compact", "/responses/input_tokens", "/messages",
	"/messages/count_tokens", "/embeddings", "/models", "/images/generations", "/images/edits", "/audio/speech",
}

// ViteProxiedGatewayPaths lists the exact paths that the development server of
// the dashboard passes on to the gateway.
var ViteProxiedGatewayPaths = slices.DeleteFunc(slices.Clone(GatewayExactPaths), func(path string) bool {
	return path == "/responses/compact" || path == "/responses/input_tokens" || path == "/messages/count_tokens"
})

// IsGatewayPath reports whether the gateway, not the dashboard, serves a path.
func IsGatewayPath(path string) bool {
	return slices.Contains(GatewayExactPaths, path) ||
		slices.ContainsFunc(GatewayPathPrefixes, func(prefix string) bool { return strings.HasPrefix(path, prefix) })
}
