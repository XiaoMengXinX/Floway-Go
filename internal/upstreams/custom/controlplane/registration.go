package controlplane

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom"
	defaults "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom/shared"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var ConfigSchema = z.Object(
	z.F("baseUrl", z.String().Min(1)),
	z.F("endpoints", cp.ModelEndpointsSchema),
	z.F("apiKey", z.String()),
	z.F("pathOverrides", z.Record(z.String(), z.String()).Nullable().ExactOptional()),
	z.F("clientProfile", z.Nullable(z.Enum(shared.ClientProfiles...)).ExactOptional()),
	z.F("ingressHeadersRules", z.Array(z.StrictObject(z.F("key", z.String()), z.F("value", z.String().Nullable())))),
	z.F("modelsFetch", z.Object(z.F("enabled", z.Boolean()), z.F("authStyle", z.Enum(custom.AuthStyles...)), z.F("endpoint", z.String().ExactOptional())).ExactOptional()),
	z.F("openaiResponsesRetentionSeconds", z.Number().Int().Min(0).Max(defaults.OpenAIResponsesRetentionMaxSeconds).ExactOptional()),
	z.F("openaiResponsesWebSocket", z.Boolean().ExactOptional()),
)
var ManualModelsSchema = z.Array(cp.UpstreamModelSchema)

func mergeConfigPatch(existing, patch jsonx.Value) (jsonx.Value, error) {
	config, _ := existing.(*jsonx.Object)
	out := config.ShallowCopy()
	changes := patch.(*jsonx.Object)
	out.Assign(changes)
	for _, key := range []string{"pathOverrides", "clientProfile"} {
		if changes.Field(key) == nil {
			out.Delete(key)
		}
	}
	return cp.CloneValue(out), nil
}

var Registration = &cp.Registration{
	Kind: "custom", Runtime: custom.Registration,
	CreateBodyFields: []z.Field{z.F("config", ConfigSchema), z.F("manual_models", ManualModelsSchema.ExactOptional())},
	NormalizeConfig:  normalizeConfig, MergeConfigPatch: mergeConfigPatch,
	ValidateManualModels: custom.ValidateManualModels,
	SerializeRedacted:    serialize(true), SerializeFull: serialize(false), SerializeBlueprint: blueprint,
}

func normalizeConfig(record *shared.UpstreamRecord) (jsonx.Value, error) {
	r, err := custom.AssertUpstreamRecord(record)
	if err != nil {
		return nil, err
	}
	return r.Config, nil
}

func serialized(base, config *jsonx.Object, manual []jsonx.Value) *jsonx.Object {
	result := base.ShallowCopy()
	result.Set("kind", "custom")
	result.Set("config", config)
	models := jsonx.NewArray()
	for _, m := range manual {
		models.Append(cp.CloneValue(m))
	}
	result.Set("manual_models", models)
	result.Set("state", nil)
	return result
}

func serialize(redact bool) cp.RecordSerializer {
	return cp.ObjectSerializer(func(base *jsonx.Object, record *shared.UpstreamRecord, manual []jsonx.Value) (*jsonx.Object, error) {
		raw, err := normalizeConfig(record)
		if err != nil {
			return nil, err
		}
		if _, err = cp.StatelessUpstream(record); err != nil {
			return nil, err
		}
		config := raw.(*jsonx.Object)
		if redact {
			config.Set("apiKeySet", cp.HasSecret(config.Field("apiKey")))
			config.Delete("apiKey")
		}
		return serialized(base, config, manual), nil
	})
}

func blueprint(base *jsonx.Object) *jsonx.Object {
	config := jsonx.NewObject(jsonx.M("baseUrl", ""), jsonx.M("apiKey", ""),
		jsonx.M("endpoints", jsonx.NewObject(jsonx.M("openaiChatCompletions", jsonx.NewObject()))),
		jsonx.M("ingressHeadersRules", jsonx.NewArray()),
		jsonx.M("modelsFetch", jsonx.NewObject(jsonx.M("enabled", true), jsonx.M("authStyle", "bearer"))),
		jsonx.M("openaiResponsesRetentionSeconds", jsonx.Int(0)), jsonx.M("openaiResponsesWebSocket", false))
	return serialized(base, config, nil)
}
