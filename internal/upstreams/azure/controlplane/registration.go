package controlplane

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/azure"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"

	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var ConfigSchema = z.Object(z.F("endpoint", z.String().Min(1)), z.F("apiKey", z.String().ExactOptional()))
var ManualModelsSchema = z.Array(cp.UpstreamModelSchema).NonEmpty("manual_models must be a non-empty array").Refine(func(v jsonx.Value) bool {
	for _, m := range v.(*jsonx.Array).All() {
		if m.(*jsonx.Object).Field("kind") == "rerank" {
			return false
		}
	}
	return true
}, "rerank models require a custom upstream")
var Registration = &cp.Registration{
	Kind: "azure", Runtime: azure.Registration,
	CreateBodyFields:     []z.Field{z.F("config", ConfigSchema), z.F("manual_models", ManualModelsSchema)},
	NormalizeConfig:      normalizeConfig,
	ValidateManualModels: azure.ValidateManualModels,
	SerializeRedacted:    serialize(true), SerializeFull: serialize(false), SerializeBlueprint: blueprint,
}

func normalizeConfig(record *shared.UpstreamRecord) (jsonx.Value, error) {
	r, err := azure.AssertUpstreamRecord(record)
	if err != nil {
		return nil, err
	}
	return r.Config, nil
}

func serialized(base, config *jsonx.Object, manual []jsonx.Value) *jsonx.Object {
	result := base.ShallowCopy()
	result.Set("kind", "azure")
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
	config := jsonx.NewObject(jsonx.M("endpoint", ""), jsonx.M("apiKey", ""))
	return serialized(base, config, nil)
}
