package dataplane

import (
	"fmt"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/audio"
	anthropic "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/anthropicmessages"
	gemini "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/geminigeneratecontent"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/openaichatcompletions"
	responses "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/completions"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/embeddings"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/image"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/imagecommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/rerank"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/search"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

// New returns the process-wide graph backed by core.Registry.
func New() *DataPlane { return sharedPlane() }

// GenerateContent and CountTokens share one HTTP action route.
var geminiRouteSpillSchema = &jsonx.SpillSchema{Fields: map[string]*jsonx.SpillSchema{
	"contents":               geminigeneratecontent.PayloadSpillSchema.Field("contents"),
	"systemInstruction":      geminigeneratecontent.PayloadSpillSchema.Field("systemInstruction"),
	"generateContentRequest": geminigeneratecontent.PayloadSpillSchema,
}}

var sharedPlane = sync.OnceValue(func() *DataPlane {
	targets := map[core.ProtocolOp]*pipeline.Pipeline{
		core.OpenAIChatCompletions:            chat.Target,
		core.OpenAIResponses:                  responses.Target,
		core.OpenAIResponsesInputTokens:       responses.InputTokensTarget,
		core.AnthropicMessages:                anthropic.Target,
		core.AnthropicMessagesCountTokens:     anthropic.CountTokensTarget,
		core.GeminiGenerateContent:            gemini.Target,
		core.GeminiGenerateContentCountTokens: gemini.CountTokensTarget,
		core.OpenAIImagesGenerations:          imagecommon.OpenAIImagesGenerationsTarget,
		core.OpenAIImagesEdits:                imagecommon.OpenAIImagesEditsTarget,
	}
	images := image.NewRoutes(gemini.Target)
	var plane *DataPlane
	graph := Pipelines{
		Decision:                     decision.NewSubRequest(),
		OpenAIChatCompletions:        chat.NewSubRequest(targets),
		AlphaSearch:                  search.AlphaSearchSubRequestPipeline,
		OpenAIImagesEdits:            images.EditsSubRequest,
		OpenAIImagesGenerations:      images.GenerationsSubRequest,
		OpenAIResponsesWebSocketTurn: responses.NewTurnPipeline(targets),
		OpenAIResponsesWebSocket: responses.NewWebSocketPipeline(func() *pipeline.Compiled {
			compiled, err := plane.GetCompiledDataPlane()
			if err != nil {
				panic(err)
			}
			return compiled.OpenAIResponsesWebSocketTurn
		}),
		HTTPRoutes: map[string]common.GatewayHTTPRoute{
			"alphaSearch":                  search.AlphaSearchRoute,
			"openaiChatCompletions":        chat.NewRoute(targets).WithSpillSchema(openaichatcompletions.PayloadSpillSchema),
			"openaiResponses":              responses.NewRoute(targets).WithSpillSchema(openairesponses.PayloadSpillSchema),
			"openaiResponsesCompact":       responses.NewCompactRoute(targets).WithSpillSchema(openairesponses.PayloadSpillSchema),
			"openaiResponsesInputTokens":   responses.NewInputTokensRoute(targets).WithSpillSchema(openairesponses.PayloadSpillSchema),
			"anthropicMessages":            anthropic.NewRoute(targets).WithSpillSchema(anthropicmessages.PayloadSpillSchema),
			"anthropicMessagesCountTokens": anthropic.NewCountTokensRoute(targets).WithSpillSchema(anthropicmessages.PayloadSpillSchema),
			"geminiGenerateContent":        gemini.NewRoute(targets).WithSpillSchema(geminiRouteSpillSchema),
			"openaiEmbeddings":             embeddings.OpenAIEmbeddingsRoute,
			"openaiCompletions":            completions.OpenAICompletionsRoute,
			"openaiImagesGenerations":      images.Generations,
			"openaiImagesEdits":            images.Edits.WithSpillSchema(openaiimages.EditsSpillSchema),
			"openaiAudioSpeech":            audio.OpenAIAudioSpeechRoute,
			"openaiAudioTranscriptions":    audio.OpenAIAudioTranscriptionsRoute,
			"cohereV1Rerank":               rerank.CohereV1RerankRoute,
			"cohereV2Rerank":               rerank.CohereV2RerankRoute,
			"jinaV1Rerank":                 rerank.JinaV1RerankRoute,
			"voyageV1Rerank":               rerank.VoyageV1RerankRoute,
			"typesafeSystemOne":            decision.TypesafeSystemOneRoute,
			"openAiDecisions":              decision.OpenAIDecisionsRoute,
			"geminiDecisions":              decision.GeminiDecisionsRoute,
		},
	}
	plane = NewDataPlane(graph)
	responses.SetHostedSubRequestResolver(plane.hostedPipeline)
	anthropic.SetClassifierResolver(plane.hostedPipeline)
	return plane
})

func (d *DataPlane) hostedPipeline(op core.ProtocolOp) (*pipeline.Compiled, error) {
	compiled, err := d.GetCompiledDataPlane()
	if err != nil {
		return nil, err
	}
	switch op {
	case core.Decision:
		return compiled.Decision, nil
	case core.OpenAIChatCompletions:
		return compiled.OpenAIChatCompletions, nil
	case core.AlphaSearch:
		return compiled.AlphaSearch, nil
	case core.OpenAIImagesEdits:
		return compiled.OpenAIImagesEdits, nil
	case core.OpenAIImagesGenerations:
		return compiled.OpenAIImagesGenerations, nil
	default:
		return nil, fmt.Errorf("unsupported hosted operation %q", op)
	}
}
