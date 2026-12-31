package shared

import (
	"fmt"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var PipelineStageAnchors = []string{
	"before-read-body",
	"after-parse",
	"after-routing",
	"per-attempt",
}

var DataPlanePipelineRouteKeys = []string{
	"alphaSearch",
	"openaiChatCompletions",
	"openaiResponses",
	"openaiResponsesCompact",
	"openaiResponsesInputTokens",
	"anthropicMessages",
	"anthropicMessagesCountTokens",
	"geminiGenerateContent",
	"openaiEmbeddings",
	"openaiCompletions",
	"openaiImagesGenerations",
	"openaiImagesEdits",
	"openaiAudioSpeech",
	"openaiAudioTranscriptions",
	"cohereV1Rerank",
	"cohereV2Rerank",
	"jinaV1Rerank",
	"voyageV1Rerank",
	"typesafeSystemOne",
	"openAiDecisions",
	"geminiDecisions",
}

const (
	PluginStorageMaxKeyLength     = 512
	PluginStorageDefaultListLimit = 1000
	PluginStorageMaxListLimit     = 10000
	PluginKVMaxValueBytes         = 1048576
)

func FormatNamespacedContributionID(pluginID, slug string) string { return pluginID + ":" + slug }

func IsNamespacedContributionID(id string) bool {
	return PluginNamespacedContributionIDPattern.MatchString(id)
}

func ParseOwnedContributionSlug(pluginID, id string) (string, bool) {
	slug, ok := strings.CutPrefix(id, pluginID+":")
	if !ok || !PluginContributionSlugPattern.MatchString(slug) {
		return "", false
	}
	return slug, true
}

func HasDeclaredContribution(c *jsonx.Object, kind string) bool {
	switch kind {
	case "upstreams", "pipelineStages", "scheduledJobs":
		a, _ := c.Array(kind)
		return a.Len() > 0
	case "modelsCatalog", "customModelMetadata", "controlRoutes", "panel":
		return c.Has(kind)
	}
	return false
}

func uniqueStrings(v any) bool {
	seen := map[string]bool{}
	for _, value := range v.(*jsonx.Array).All() {
		key := value.(string)
		if seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}

func uniqueContributions(field, key string) func(any) bool {
	return func(v any) bool {
		a, _ := v.(*jsonx.Object).Array(field)
		return hasUniqueKeys(a, func(item *jsonx.Object) string { return item.Field(key).(string) })
	}
}

func contributionIDField(label string) zodx.Field {
	return zodx.F("id", zodx.String().Refine(func(v any) bool {
		return IsNamespacedContributionID(v.(string))
	}, label+` id must be "<pluginId>:<slug>"`))
}

var (
	moduleList                       = zodx.Array(nonEmpty).Refine(uniqueStrings, "List must not contain duplicate entries").ExactOptional()
	internalHostModulesSchema        = zodx.StrictObject(zodx.F("server", moduleList), zodx.F("web", moduleList))
	PluginUpstreamContributionSchema = zodx.StrictObject(
		zodx.F("kind", zodx.String().Regex(PluginContributionIDPattern, `Upstream kind must be "<pluginId>:<slug>" or a bare built-in slug`)),
		zodx.F("displayName", localizedTextSchema),
		zodx.F("overridesBuiltin", zodx.Boolean().ExactOptional()))
	orderField   = zodx.F("order", zodx.Number().Int().ExactOptional())
	catalogEntry = zodx.StrictObject(
		contributionIDField("Models catalog contribution"), orderField)
	catalogSchema = zodx.StrictObject(
		zodx.F("transforms", zodx.Array(catalogEntry).Min(1, "contributions.modelsCatalog.transforms must contain at least one transform when provided").ExactOptional()),
		zodx.F("formatters", zodx.Array(catalogEntry).Min(1, "contributions.modelsCatalog.formatters must contain at least one formatter when provided").ExactOptional()),
	).Refine(func(v any) bool {
		c := v.(*jsonx.Object)
		return c.Has("transforms") || c.Has("formatters")
	}, "contributions.modelsCatalog must declare at least one transform or formatter").
		Refine(uniqueContributions("transforms", "id"), "contributions.modelsCatalog.transforms contains duplicate transform ids").
		Refine(uniqueContributions("formatters", "id"), "contributions.modelsCatalog.formatters contains duplicate formatter ids")
	stageSchema = zodx.StrictObject(
		contributionIDField("Pipeline stage"),
		zodx.F("anchor", zodx.Enum(PipelineStageAnchors...)),
		zodx.F("routes", zodx.Array(zodx.Enum(DataPlanePipelineRouteKeys...)).Min(1).Refine(uniqueStrings, "Pipeline stage routes must not contain duplicate entries").ExactOptional()),
		orderField)
	jobSchema = zodx.StrictObject(
		contributionIDField("Scheduled job"),
		zodx.F("intervalMs", zodx.Number().Refine(func(v any) bool {
			n, ok := jsonx.ReadSafeInteger(v)
			return ok && n > 0
		}, "Scheduled job intervalMs must be a positive safe integer")))
	contributionsSchema = zodx.StrictObject(
		zodx.F("upstreams", zodx.Array(PluginUpstreamContributionSchema).ExactOptional()),
		zodx.F("customModelMetadata", zodx.StrictObject().ExactOptional()),
		zodx.F("modelsCatalog", catalogSchema.ExactOptional()),
		zodx.F("pipelineStages", zodx.Array(stageSchema).Min(1, "contributions.pipelineStages must contain at least one stage when provided").ExactOptional()),
		zodx.F("scheduledJobs", zodx.Array(jobSchema).Min(1, "contributions.scheduledJobs must contain at least one job when provided").ExactOptional()),
		zodx.F("controlRoutes", zodx.StrictObject(zodx.F("auth", zodx.Enum("admin", "authenticated").Default("admin"))).ExactOptional()),
		zodx.F("panel", zodx.StrictObject(zodx.F("title", localizedTextSchema.ExactOptional())).ExactOptional()),
	).Refine(uniqueContributions("upstreams", "kind"), "contributions.upstreams contains duplicate upstream kinds", "upstreams").
		Refine(uniqueContributions("pipelineStages", "id"), "contributions.pipelineStages contains duplicate stage ids", "pipelineStages").
		Refine(uniqueContributions("scheduledJobs", "id"), "contributions.scheduledJobs contains duplicate job ids", "scheduledJobs")
)

func ValidatePluginContributions(pluginID string, c *jsonx.Object, hasServer, hasWeb bool, r *zodx.Refinement) {
	requireServer := func(key string) {
		if !hasServer && HasDeclaredContribution(c, key) {
			msg := "contributions." + key + " requires a server entry"
			if key == "controlRoutes" {
				msg += "."
			}
			r.AddIssueAt(msg, "contributions", key)
		}
	}
	requireServer("modelsCatalog")
	requireServer("controlRoutes")
	if !hasWeb && c.Has("panel") {
		r.AddIssueAt("contributions.panel requires a web entry.", "contributions", "panel")
	}
	upstreams, _ := c.Array("upstreams")
	for i, item := range upstreams.All() {
		up := item.(*jsonx.Object)
		kind, _ := up.String("kind")
		if !PluginContributionIDPattern.MatchString(kind) {
			continue
		}
		override, _ := up.Bool("overridesBuiltin")
		if override {
			if !PluginContributionSlugPattern.MatchString(kind) {
				r.AddIssueAt(fmt.Sprintf(`Built-in override upstream kind "%s" must be a bare built-in slug without a plugin namespace.`, kind), "contributions", "upstreams", i, "kind")
			}
		} else if _, ok := ParseOwnedContributionSlug(pluginID, kind); !ok {
			r.AddIssueAt(fmt.Sprintf(`Upstream kind "%s" must be namespaced as "%s:<slug>" (or set overridesBuiltin: true to replace a built-in upstream).`, kind, pluginID), "contributions", "upstreams", i, "kind")
		}
	}
	checkIDs := func(parent *jsonx.Object, key, label string, path ...any) {
		items, _ := parent.Array(key)
		for i, item := range items.All() {
			id, _ := item.(*jsonx.Object).String("id")
			if _, ok := ParseOwnedContributionSlug(pluginID, id); !ok && IsNamespacedContributionID(id) {
				r.AddIssueAt(fmt.Sprintf(`%s id "%s" must be namespaced as "%s:<slug>".`, label, id, pluginID), append(path, key, i, "id")...)
			}
		}
	}
	catalog, _ := c.Object("modelsCatalog")
	checkIDs(catalog, "transforms", "Models catalog transform", "contributions", "modelsCatalog")
	checkIDs(catalog, "formatters", "Models catalog formatter", "contributions", "modelsCatalog")
	requireServer("customModelMetadata")
	requireServer("pipelineStages")
	checkIDs(c, "pipelineStages", "Pipeline stage", "contributions")
	requireServer("scheduledJobs")
	checkIDs(c, "scheduledJobs", "Scheduled job", "contributions")
}
