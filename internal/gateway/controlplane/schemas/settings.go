package schemas

import (
	"context"
	"errors"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var nonemptyString = z.String().Min(1)

var UpdateUpstreamBody = z.Object(
	z.F("kind", z.String().Regex(shared.UpstreamKindPattern, "Invalid upstream kind").ExactOptional()),
	z.F("name", nonemptyString.ExactOptional()),
	z.F("enabled", z.Boolean().ExactOptional()),
	z.F("usage_refresh_interval_minutes", z.Number().Int().NonNegative().ExactOptional()),
	z.F("sort_order", z.Never().Message("Use the upstream reorder endpoint to change sort_order.").ExactOptional()),
	z.F("option_overrides", cp.OptionOverridesSchema.ExactOptional()),
	z.F("disabled_public_model_ids", cp.DisabledPublicModelIDsSchema.ExactOptional()),
	z.F("proxy_fallback_list", cp.ProxyFallbackListSchema.ExactOptional()),
	z.F("model_prefix", cp.ModelPrefixSchema.ExactOptional()),
	z.F("hue", cp.UpstreamHueSchema.ExactOptional()),
	z.F("config", z.Record(z.String(), z.Unknown()).ExactOptional()),
	z.F("manual_models", z.Array(cp.UpstreamModelSchema).ExactOptional()),
)
var ReorderUpstreamsBody = reorder(nonemptyString, true, "Reordering must change the order while preserving exactly the same upstream IDs.")
var UpstreamOptionsQuery = z.Object(z.F("view", z.Enum("key", "view", "all").ExactOptional()))

var dialTimeoutSecondsSchema = z.Number().Int().Min(1).Max(600)
var timeoutField = z.F("dial_timeout_seconds", dialTimeoutSecondsSchema.Nullable().ExactOptional())
var proxyName = nonemptyString.Max(200)
var CreateProxyBody = z.Object(z.F("name", proxyName), z.F("url", nonemptyString), timeoutField)
var UpdateProxyBody = z.Object(z.F("name", proxyName.ExactOptional()), z.F("url", nonemptyString.ExactOptional()), timeoutField)
var TestProxyBody = z.Object(z.F("url", nonemptyString), timeoutField, z.F("anchor", z.Enum("ipify", "aws", "ident.me-v6").ExactOptional()))
var ResetBackoffBody = z.Object(z.F("upstream_id", nonemptyString.ExactOptional()))
var ProxyOptionsQuery = z.Object(z.F("upstream_id", nonemptyString))

var searchKey = z.Object(z.F("apiKey", z.String()))
var WebSearchConfigSchema = z.Object(
	z.F("backend", z.Enum("disabled", "tavily", "microsoft-web-iq", "jina")),
	z.F("tavily", searchKey), z.F("microsoftWebIq", searchKey), z.F("jina", searchKey),
	z.F("passthroughOpenAiSearch", z.Object(z.F("enabled", z.Boolean()), z.F("upstreamId", z.String()), z.F("model", z.String()))),
).SuperRefine(func(v j.Value, r *z.Refinement) {
	p, _ := v.(*j.Object).Object("passthroughOpenAiSearch")
	if p.Field("enabled") != true {
		return
	}
	if j.Trim(p.Field("upstreamId").(string)) == "" {
		r.AddIssueAt("Select an upstream", "passthroughOpenAiSearch", "upstreamId")
	}
	if j.Trim(p.Field("model").(string)) == "" {
		r.AddIssueAt("Select a model", "passthroughOpenAiSearch", "model")
	}
})

var generationAliasReasoningSchema = z.StrictObject(
	z.F("effort", nonemptyString.ExactOptional()), z.F("budget_tokens", z.Number().Int().NonNegative().ExactOptional()),
	z.F("adaptive", z.Boolean().ExactOptional()), z.F("summary", nonemptyString.ExactOptional()),
).Refine(func(v j.Value) bool {
	o := v.(*j.Object)
	return o.Field("adaptive") != true || !o.Has("budget_tokens")
}, "reasoning.adaptive=true cannot be combined with reasoning.budget_tokens — adaptive mode auto-determines the budget", "budget_tokens")
var generationAliasRulesSchema = z.StrictObject(
	z.F("reasoning", generationAliasReasoningSchema.ExactOptional()),
	z.F("verbosity", nonemptyString.ExactOptional()), z.F("serviceTier", nonemptyString.ExactOptional()),
)
var aliasTargetSchema = z.Object(z.F("target_model_id", nonemptyString), z.F("rules", z.Record(z.String(), z.Unknown())))
var announcedMetadataSchema = z.Object(z.F("limits", cp.LimitsSchema.ExactOptional()), z.F("generation", cp.GenerationSchema.ExactOptional()))
var aliasBaseShape = []z.Field{
	z.F("name", nonemptyString), z.F("kind", z.Enum(shared.ModelKinds...)), z.F("selection", z.Enum("random", "first-available")),
	z.F("display_name", nonemptyString.Nullable()), z.F("visible_in_models_list", z.Boolean()),
	z.F("targets", z.Array(aliasTargetSchema).Min(1)), z.F("announced_metadata", announcedMetadataSchema.Nullable()),
	z.F("sort_order", z.Number().Int().ExactOptional()),
}
var aliasBodyCore = z.Object(aliasBaseShape...)

func aliasBodyRulesRefinement(v j.Value, r *z.Refinement) {
	o := v.(*j.Object)
	kind, _ := o.String("kind")
	targets, _ := o.Array("targets")
	for i, target := range targets.All() {
		rules, _ := target.(*j.Object).Object("rules")
		if kind == "generation" {
			// This second pass only contributes issues. The first pass fixes wire key order.
			result, _ := generationAliasRulesSchema.Run(context.Background(), rules)
			for _, issue := range result.Issues {
				r.AddIssue(issue.Message, append([]any{"targets", i, "rules"}, issue.Path...)...)
			}
		} else if rules.Len() > 0 {
			r.AddIssue("rules must be empty for kind="+kind, "targets", i, "rules")
		}
	}
	meta, _ := o.Object("announced_metadata")
	if kind != "generation" && meta.Has("generation") {
		r.AddIssue("announced_metadata.generation is only allowed for kind='generation' aliases", "announced_metadata", "generation")
	}
}

var CreateAliasBody = aliasBodyCore.SuperRefine(aliasBodyRulesRefinement)
var UpdateAliasBody = aliasBodyCore.SuperRefine(aliasBodyRulesRefinement)

const SiteNameMaxLength = 64

var PublicOriginSchema = z.String().Trim().Transform(func(v j.Value) (j.Value, error) {
	raw := v.(string)
	if raw == "" {
		return nil, nil
	}
	origin, issue := contracts.ParsePublicOrigin(raw)
	switch issue {
	case "":
		return origin, nil
	case contracts.SignInURLOriginOnly:
		u, _ := contracts.ParseSignInURL(raw)
		return nil, errors.New("External URL must be an origin without a path, such as " + u.Origin())
	default:
		return nil, errors.New(signInURLError("External URL", issue))
	}
}).Nullable()

var SiteSettingsBody = z.Object(
	z.F("site_name", z.String().Max(SiteNameMaxLength, "site_name must be at most 64 characters").Nullish()),
	z.F("public_origin", PublicOriginSchema),
	z.F("offload_large_request_fields", z.Boolean().Nullable()),
).Transform(func(v j.Value) (j.Value, error) {
	o := v.(*j.Object)
	name, _ := o.String("site_name")
	var normalized j.Value
	if name = j.Trim(name); name != "" {
		normalized = name
	}
	return j.NewObject(j.M("site_name", normalized), j.M("public_origin", o.Field("public_origin")), j.M("offload_large_request_fields", o.Field("offload_large_request_fields"))), nil
})

const ExportVersion = 40

var ImportBody = z.Object(
	z.F("version", z.Literal(ExportVersion).Message("version must be 40 — older export formats are not supported; re-export from the current deployment")),
	z.F("mode", z.Enum("merge", "replace").Message("mode must be 'merge' or 'replace'")),
	z.F("data", z.Unknown().ExactOptional()),
)
var ExportQuery = z.Object(z.F("include_performance", z.String().ExactOptional()))
