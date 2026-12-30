package controlplane

import (
	"context"
	"errors"
	"net/http"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane/usageapi"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	vendor "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/ollama"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var ConfigSchema = z.Object(z.F("baseUrl", z.String().Min(1)), z.F("apiKey", z.String().Nullable().ExactOptional()), z.F("cloudUsage", z.Boolean().ExactOptional()))
var ManualModelsSchema = z.Array(cp.UpstreamModelSchema).Refine(func(v any) bool {
	for _, item := range v.(*j.Array).All() {
		if item.(*j.Object).Field("kind") == "rerank" {
			return false
		}
	}
	return true
}, "rerank models require a custom upstream")

func normalize(record *s.UpstreamRecord) (any, error) {
	u, err := vendor.AssertRecord(record)
	if err != nil {
		return nil, err
	}
	return u.Config, nil
}

func serializer(redacted bool) cp.RecordSerializer {
	return cp.ObjectSerializer(func(base *j.Object, record *s.UpstreamRecord, manual []j.Value) (*j.Object, error) {
		u, err := vendor.AssertRecord(record)
		if err != nil {
			return nil, err
		}
		config := u.Config.(*j.Object)
		out := base.ShallowCopy()
		out.Set("kind", vendor.Kind)
		if redacted {
			out.Set("config", j.NewObject(j.M("baseUrl", config.Field("baseUrl")), j.M("cloudUsage", config.Field("cloudUsage")), j.M("apiKeySet", cp.HasSecret(config.Field("apiKey")))))
		} else {
			out.Set("config", cp.CloneValue(config))
		}
		items := j.NewArray()
		for _, item := range manual {
			items.Append(cp.CloneValue(item))
		}
		out.Set("manual_models", items)
		var state any
		if u.State != nil {
			state, err = vendor.ReadUpstreamState(u.State)
			if err != nil {
				return nil, err
			}
		}
		out.Set("state", state)
		return out, nil
	})
}

func blueprint(base *j.Object) *j.Object {
	out := base.ShallowCopy()
	out.Set("kind", vendor.Kind)
	out.Set("config", j.NewObject(j.M("baseUrl", ""), j.M("apiKey", ""), j.M("cloudUsage", false)))
	out.Set("manual_models", j.NewArray())
	out.Set("state", nil)
	return out
}

func refresh(ctx context.Context, id string, c *j.Object, f httpx.Fetcher, repo *core.RuntimeRepo) (int, *j.Object) {
	if !vendor.IsUsageEnabled(c) {
		return usageapi.Failure(400, errors.New("This upstream does not have Ollama Cloud usage enabled with an API key"))
	}
	done := make(chan any, 1)
	go func() {
		var account *j.Object
		var err error
		if id == "" {
			account, err = vendor.FetchAccount(ctx, c, f)
		} else {
			account, err = vendor.RefreshAccount(ctx, id, c, f, repo, nil)
		}
		if err != nil {
			done <- nil
		} else {
			done <- account
		}
	}()
	observation, err := vendor.RefreshUsageProbe(ctx, id, c, f, repo, nil)
	if err != nil {
		return usageapi.Failure(502, err)
	}
	return 200, j.NewObject(j.M("observation", observation), j.M("account", <-done))
}

func NewRoutes(deps cp.RouteDeps, resolve usageapi.Resolver) http.Handler {
	route := usageapi.Route{Kind: vendor.Kind, WrongKind: "Upstream is not an Ollama upstream", ParseConfig: vendor.ParseConfig, Refresh: refresh}
	return route.Handler(deps, resolve)
}

var Registration = &cp.Registration{
	Kind: vendor.Kind, Runtime: vendor.Registration, CreateBodyFields: []z.Field{z.F("config", ConfigSchema), z.F("manual_models", ManualModelsSchema.ExactOptional())},
	NormalizeConfig: normalize, ValidateManualModels: vendor.ValidateManualModels,
	SerializeRedacted: serializer(true), SerializeFull: serializer(false), SerializeBlueprint: blueprint,
	CreateRoutes: func(deps cp.RouteDeps) http.Handler { return NewRoutes(deps, usageapi.Resolve) },
}
