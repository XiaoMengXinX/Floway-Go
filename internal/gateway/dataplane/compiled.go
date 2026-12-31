package dataplane

import (
	"sync"
	"sync/atomic"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
)

// Pipelines is the graph shared by all handlers of a data plane.
type Pipelines struct {
	Decision, OpenAIChatCompletions                         *pipeline.Pipeline
	AlphaSearch, OpenAIImagesEdits, OpenAIImagesGenerations *pipeline.Pipeline
	OpenAIResponsesWebSocketTurn, OpenAIResponsesWebSocket  *pipeline.Pipeline
	HTTPRoutes                                              map[string]common.GatewayHTTPRoute
}

type CompiledDataPlane struct {
	Decision, OpenAIChatCompletions                         *pipeline.Compiled
	AlphaSearch, OpenAIImagesEdits, OpenAIImagesGenerations *pipeline.Compiled
	OpenAIResponsesWebSocketTurn, OpenAIResponsesWebSocket  *pipeline.Compiled
	HTTPRoutes                                              map[string]common.CompiledGatewayHTTPRoute
}

var httpRouteKeys = []string{
	"alphaSearch", "openaiChatCompletions", "openaiResponses", "openaiResponsesCompact", "openaiResponsesInputTokens",
	"anthropicMessages", "anthropicMessagesCountTokens", "geminiGenerateContent",
	"openaiEmbeddings", "openaiCompletions", "openaiImagesGenerations", "openaiImagesEdits",
	"openaiAudioSpeech", "openaiAudioTranscriptions", "cohereV1Rerank", "cohereV2Rerank", "jinaV1Rerank",
	"voyageV1Rerank", "typesafeSystemOne", "openAiDecisions", "geminiDecisions",
}

func compileHTTPRoute(route common.GatewayHTTPRoute, anchors common.RoutePluginAnchors) (common.CompiledGatewayHTTPRoute, error) {
	if route.WithStages != nil {
		anchors.ReadBody = true
		route.Pipeline = route.WithStages(anchors)
	}
	entry, err := pipeline.Compile(route.Pipeline)
	return common.CompiledGatewayHTTPRoute{RawBody: anchors.ReadBody, Entry: entry, RenderHostError: route.RenderHostError, SpillSchema: route.SpillSchema}, err
}

func compileAllDataPlanePipelines(p Pipelines) (*CompiledDataPlane, error) {
	out := &CompiledDataPlane{HTTPRoutes: make(map[string]common.CompiledGatewayHTTPRoute, len(httpRouteKeys))}
	for _, entry := range []struct {
		source *pipeline.Pipeline
		target **pipeline.Compiled
	}{
		{p.Decision, &out.Decision},
		{p.OpenAIChatCompletions, &out.OpenAIChatCompletions},
		{p.AlphaSearch, &out.AlphaSearch},
		{p.OpenAIImagesEdits, &out.OpenAIImagesEdits},
		{p.OpenAIImagesGenerations, &out.OpenAIImagesGenerations},
		{p.OpenAIResponsesWebSocketTurn, &out.OpenAIResponsesWebSocketTurn},
		{p.OpenAIResponsesWebSocket, &out.OpenAIResponsesWebSocket},
	} {
		compiled, err := pipeline.Compile(entry.source)
		if err != nil {
			return nil, err
		}
		*entry.target = compiled
	}
	for _, key := range httpRouteKeys {
		route, err := compileHTTPRoute(p.HTTPRoutes[key], common.RoutePluginAnchors{})
		if err != nil {
			return nil, err
		}
		out.HTTPRoutes[key] = route
	}
	return out, nil
}

type DataPlane struct {
	graph    Pipelines
	overlays map[string][]PluginStage
	baseline *CompiledDataPlane
	prepared map[string]common.CompiledGatewayHTTPRoute
	mu       sync.Mutex
	cached   atomic.Pointer[CompiledDataPlane]
}

// NewDataPlane takes ownership of the assembled graph. Plugin overlays are
// resolved when compiling each snapshot.
func NewDataPlane(p Pipelines) *DataPlane {
	return &DataPlane{graph: p, overlays: map[string][]PluginStage{}, prepared: map[string]common.CompiledGatewayHTTPRoute{}}
}

func (d *DataPlane) GetCompiledDataPlane() (*CompiledDataPlane, error) {
	if cached := d.cached.Load(); cached != nil {
		return cached, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if cached := d.cached.Load(); cached != nil {
		return cached, nil
	}
	return d.publish()
}

func (d *DataPlane) RebuildCompiledDataPlane() (*CompiledDataPlane, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.publish()
}

func (d *DataPlane) publish() (*CompiledDataPlane, error) {
	base, err := compileAllDataPlanePipelines(d.graph)
	if err != nil {
		return nil, err
	}
	d.baseline = base
	clear(d.prepared)
	return d.publishStages()
}

func (d *DataPlane) ResetCompiledDataPlaneForTesting() {
	d.mu.Lock()
	d.cached.Store(nil)
	d.baseline = nil
	clear(d.prepared)
	d.mu.Unlock()
	branchCache.Lock()
	branchCache.version = -1
	branchCache.byOp = nil
	branchCache.Unlock()
}
