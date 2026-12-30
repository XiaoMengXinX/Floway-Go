// Package controlplane registers Vertex AI with the management API.
package controlplane

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/vertex"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var ConfigSchema = z.Object(z.F("projectId", z.String().ExactOptional()), z.F("location", z.String().Min(1)), z.F("credentials", z.String().ExactOptional()))
var ManualModelsSchema = z.Array(cp.UpstreamModelSchema).NonEmpty("manual_models must be a non-empty array")
var Registration = &cp.Registration{
	Kind: "vertex", Runtime: vertex.Registration,
	CreateBodyFields:          []z.Field{z.F("config", ConfigSchema), z.F("manual_models", ManualModelsSchema)},
	NormalizeConfig:           normalizeConfig,
	StateSurvivesConfigChange: vertex.StateSurvivesConfigChange,
	ValidateManualModels:      vertex.ValidateManualModels,
	SerializeRedacted:         serialize(true), SerializeFull: serialize(false), SerializeBlueprint: blueprint,
}

func normalizeConfig(r *shared.UpstreamRecord) (jsonx.Value, error) {
	record, err := vertex.AssertUpstreamRecord(r)
	if err != nil {
		return nil, err
	}
	return record.Config, nil
}

func serialized(base, config *jsonx.Object, models []jsonx.Value, state jsonx.Value) *jsonx.Object {
	out := base.ShallowCopy()
	out.Set("kind", "vertex")
	out.Set("config", config)
	manual := jsonx.NewArray()
	for _, m := range models {
		manual.Append(cp.CloneValue(m))
	}
	out.Set("manual_models", manual)
	out.Set("state", state)
	return out
}

func serialize(redact bool) cp.RecordSerializer {
	return cp.ObjectSerializer(func(base *jsonx.Object, r *shared.UpstreamRecord, models []jsonx.Value) (*jsonx.Object, error) {
		raw, err := normalizeConfig(r)
		if err != nil {
			return nil, err
		}
		config := raw.(*jsonx.Object)
		if redact {
			config.Set("credentialsSet", cp.HasSecret(config.Field("credentials")))
			config.Delete("credentials")
		}
		var state jsonx.Value
		if r.State != nil {
			parsed, err := vertex.ReadUpstreamState(r.State)
			if err != nil {
				return nil, err
			}
			value := parsed.Value()
			if entry, ok := value.Object("accessToken"); redact && ok {
				entry.Delete("token")
			}
			state = value
		}
		return serialized(base, config, models, state), nil
	})
}

func blueprint(base *jsonx.Object) *jsonx.Object {
	config := jsonx.NewObject(jsonx.M("projectId", ""), jsonx.M("location", "global"), jsonx.M("credentials", ""))
	return serialized(base, config, nil, nil)
}
