package vertex

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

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
	jsonx.M("geminiGenerateContentWebSearch", "native"), jsonx.M("geminiGenerateContentUrlContext", "native"),
)
var Registration = &core.Registration{
	Kind: "vertex", CatalogMode: shared.LocalManualCatalog, DefaultOptions: DefaultOptions,
	Pipelines: Pipelines, ProjectManualModels: ProjectModels, GetModels: getModels,
}

func getModels(_ context.Context, r *shared.UpstreamRecord, req core.ModelsRequest) ([]shared.Model, error) {
	return ProjectModels(r, req.ManualModels)
}

func ProjectModels(r *shared.UpstreamRecord, manual []shared.ModelConfig) ([]shared.Model, error) {
	if _, err := AssertUpstreamRecord(r); err != nil {
		return nil, err
	}
	models := make([]shared.Model, 0, len(manual))
	for _, m := range manual {
		limits, _ := m.Object("limits")
		endpoints, _ := m.Object("endpoints")
		kind := shared.KindForEndpoints(endpoints)
		overrides, _ := m.Object("optionOverrides")
		scope, ok := m.Object("opaqueBlobCompatibilityScope")
		if !ok {
			scope = jsonx.NewObject(jsonx.M("bindToUpstream", true))
		}
		model := jsonx.NewObject(
			jsonx.M("id", shared.PublicModelID(m)), jsonx.M("upstreamModelId", m.Field("upstreamModelId")),
			jsonx.M("limits", limits.ShallowCopy()), jsonx.M("display_name", m.Field("display_name")), jsonx.M("pricing", m.Field("pricing")))
		if kind == shared.Generation {
			model.Set("generation", m.Field("generation"))
		}
		model.Set("kind", string(kind))
		model.Set("endpoints", endpoints)
		if kind == shared.Decision {
			model.Set("decisionTarget", jsonx.NewObject(jsonx.M("protocol", "gemini-decisions")))
		}
		model.Set("options", shared.ResolveEffectiveOptions(DefaultOptions, r.OptionOverrides, overrides))
		model.Set("opaqueBlobCompatibilityScope", scope)
		models = append(models, model)
	}
	return models, nil
}
