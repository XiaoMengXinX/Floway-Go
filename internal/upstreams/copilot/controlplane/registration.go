package controlplane

import (
	"errors"
	"fmt"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/copilot"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var Registration = &cp.Registration{
	Kind: "copilot", Runtime: copilot.Registration,
	CreateBodyFields: []z.Field{z.F("config", z.Unknown()), z.F("state", z.Unknown().ExactOptional())},
	NormalizeConfig:  func(r *shared.UpstreamRecord) (any, error) { return copilot.ParseUpstreamConfig(r.Config, nil) },
	NormalizeImportConfig: func(r *shared.UpstreamRecord) (any, error) {
		return copilot.ParseUpstreamConfig(r.Config, func(field, expected string) error { return fmt.Errorf("%s must be %s", field, expected) })
	},
	MergeConfigPatch: func(_, _ any) (any, error) {
		return nil, errors.New("Use POST /api/upstreams/copilot/oauth/device-login/poll to update copilot credentials")
	},
	ValidateCreateState: func(raw any) (any, error) {
		if raw == nil || raw == j.Undefined {
			return nil, nil
		}
		return raw, copilot.AssertUpstreamState(raw)
	},
	SerializeRedacted: serialize(true), SerializeFull: serialize(false), SerializeBlueprint: blueprint, CreateRoutes: NewRoutes,
}

func serialized(base *j.Object, config, state any) *j.Object {
	out := base.ShallowCopy()
	out.Set("kind", "copilot")
	out.Set("config", config)
	out.Set("state", state)
	return out
}

func blueprint(base *j.Object) *j.Object {
	user := j.NewObject(j.M("login", ""), j.M("avatar_url", ""), j.M("name", nil), j.M("id", j.Int(0)))
	return serialized(base, j.NewObject(j.M("githubHost", copilot.GitHubDotcomHost), j.M("githubToken", ""), j.M("user", user)), nil)
}

func serialize(redact bool) cp.RecordSerializer {
	return cp.ObjectSerializer(func(base *j.Object, r *shared.UpstreamRecord, _ []j.Value) (*j.Object, error) {
		r, err := copilot.AssertUpstreamRecord(r)
		if err != nil {
			return nil, err
		}
		if r.State != nil {
			if err := copilot.AssertUpstreamState(r.State); err != nil {
				return nil, err
			}
		}
		if !redact {
			return serialized(base, cp.CloneValue(r.Config), cp.CloneValue(r.State)), nil
		}
		config := r.Config.(*j.Object)
		config.Set("githubTokenSet", cp.HasSecret(config.Field("githubToken")))
		config.Delete("githubToken")
		var state any
		if r.State != nil {
			raw := r.State.(*j.Object)
			var token any
			if raw.Field("copilotToken") == j.Undefined {
				return nil, j.TypeErrorf("Cannot read properties of undefined (reading 'baseUrl')")
			}
			if t, ok := raw.Object("copilotToken"); ok {
				token = j.NewObject(j.M("baseUrl", t.Field("baseUrl")))
			}
			snapshot := func(name string) any {
				if v := raw.Field(name); v != j.Undefined {
					return v
				}
				return nil
			}
			state = j.NewObject(j.M("copilotToken", token), j.M("seat", snapshot("seat")), j.M("quotaSnapshot", snapshot("quotaSnapshot")))
		}
		return serialized(base, config, state), nil
	})
}
