package controlplane

import (
	"context"
	"net/http"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane/usageapi"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	vendor "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/kimicode"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/kimicode/shared"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var ConfigSchema = z.Object(z.F("region", z.Enum("china", "overseas")), z.F("apiKey", z.String().Min(1)))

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
			out.Set("config", j.NewObject(j.M("region", config.Field("region")), j.M("apiKeySet", cp.HasSecret(config.Field("apiKey")))))
		} else {
			out.Set("config", cp.CloneValue(config))
		}

		var state any
		if u.State != nil {
			state, err = shared.ReadUpstreamState(u.State)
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
	out.Set("config", j.NewObject(j.M("region", "china"), j.M("apiKey", "")))

	out.Set("state", nil)
	return out
}

func refresh(ctx context.Context, id string, c *j.Object, f httpx.Fetcher, repo *core.RuntimeRepo) (int, *j.Object) {
	var account *j.Object
	done := make(chan error, 1)
	go func() {
		value, err := vendor.RefreshAccountProbe(ctx, id, c, f, repo, nil)
		account = value
		done <- err
	}()
	observation, err := vendor.RefreshUsageProbe(ctx, id, c, f, repo, nil)
	accountErr := <-done
	if err != nil {
		return usageapi.Failure(502, err)
	}
	var data, message any
	if accountErr != nil {
		key, _ := c.String("apiKey")
		message = strings.ReplaceAll(accountErr.Error(), key, "[redacted]")
	} else {
		data = account
	}
	return 200, j.NewObject(j.M("observation", observation), j.M("account", data), j.M("accountError", message))
}

func NewRoutes(deps cp.RouteDeps, resolve usageapi.Resolver) http.Handler {
	route := usageapi.Route{Kind: vendor.Kind, WrongKind: "Upstream is not a Kimi Code upstream", ParseConfig: vendor.ParseConfig, Refresh: refresh}
	return route.Handler(deps, resolve)
}

var Registration = &cp.Registration{
	Kind: vendor.Kind, Runtime: vendor.Registration, CreateBodyFields: []z.Field{z.F("config", ConfigSchema)},
	NormalizeConfig: normalize, StateSurvivesConfigChange: vendor.StateSurvivesConfigChange,
	SerializeRedacted: serializer(true), SerializeFull: serializer(false), SerializeBlueprint: blueprint,
	CreateRoutes: func(deps cp.RouteDeps) http.Handler { return NewRoutes(deps, usageapi.Resolve) },
}
