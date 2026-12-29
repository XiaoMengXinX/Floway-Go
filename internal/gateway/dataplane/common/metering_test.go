package common

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	upstream "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func meteringIdentityJSON(id contracts.MeteredModelIdentity) *jsonx.Object {
	var price any
	if id.Pricing != nil {
		entries := jsonx.NewArray()
		for _, e := range id.Pricing.Entries {
			entries.Append(jsonx.NewObject(jsonx.M("selector", e.Selector), jsonx.M("rates", e.Rates)))
		}
		price = jsonx.NewObject(jsonx.M("entries", entries))
	}
	return jsonx.NewObject(jsonx.M("model", id.Model), jsonx.M("upstream", id.Upstream), jsonx.M("pricing", price))
}

func meteringMeasurementJSON(m shared.UsageMeasurement) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("quantities", m.Quantities), jsonx.M("serviceTier", m.ServiceTier))
}

func meteringTotals(o *jsonx.Object) shared.TokenTotals {
	n := func(k string) float64 { v, _ := o.Number(k); return v.Float64() }
	counts := shared.TokenTotals{InputTokens: n("inputTokens"), OutputTokens: n("outputTokens"), CacheRead: n("cacheRead"), CacheWrite: n("cacheWrite")}
	if o.Has("totalTokens") {
		counts.TotalTokens = new(n("totalTokens"))
	}
	return counts
}

func meteringServices() *GatewayServices {
	return &GatewayServices{Auth: &GatewayAuth{APIKey: &repo.APIKey{ID: "key1"}}, RuntimeLocation: "us"}
}

func TestMeteringVectors(t *testing.T) {
	testvec.RunFile(t, "testdata/vectors/metering.json", testvec.Options{}, func(c *testvec.Case) {
		name := c.Field("name").(string)
		o, _ := c.Arg(0).(*jsonx.Object)
		switch c.Field("symbol") {
		case "meteredIdentity":
			id, _ := o.String("id")
			c.Check(meteringIdentityJSON(MeteredIdentity(&upstream.UpstreamSnapshot{ID: id}, testvec.Arg[*jsonx.Object](c, 1))), nil)
		case "performanceMetricsContext":
			op := contracts.PerformanceOperation("chat")
			if name == "non-chat operation" {
				op = "embeddings"
			}
			m := PerformanceMetricsContext(&upstream.UpstreamSnapshot{ID: "up1"}, jsonx.NewObject(jsonx.M("id", "m1")), op, meteringServices())
			c.Check(jsonx.NewObject(jsonx.M("keyId", m.KeyID), jsonx.M("model", m.Model), jsonx.M("upstream", m.Upstream), jsonx.M("operation", string(m.Operation)), jsonx.M("runtimeLocation", m.RuntimeLocation)), nil)
		case "usageEntryFromTokenUsage":
			model, _ := o.String("model")
			u, _ := o.String("upstream")
			price, _ := o.Object("pricing")
			usage, _ := c.Arg(1).(*jsonx.Object)
			entry, err := UsageEntryFromTokenUsage(contracts.MeteredModelIdentity{Model: model, Upstream: u, Pricing: upstream.PricingOf(price)}, usage)
			out := jsonx.NewObject(jsonx.M("identity", meteringIdentityJSON(entry.Identity)))
			out.Assign(meteringMeasurementJSON(entry.UsageMeasurement))
			c.Check(out, err)
		case "tokenUsageFromBillableUsage":
			examples := map[string]string{
				"full":              `{"input":10,"cacheRead":2,"cacheWrite":3,"cacheWrite1h":1,"inputImage":4,"output":5,"outputImage":6,"tier":"priority"}`,
				"zeros dropped":     `{"input":0,"output":0,"cacheRead":1}`,
				"reasoning ignored": `{"input":1,"output":2,"reasoning":9}`,
				"tier null dropped": `{"input":1,"tier":null}`,
				"tier only":         `{"tier":"fast"}`,
				"empty":             `{}`,
			}
			if c.Arg(0) == jsonx.Undefined && len(c.Args()) == 1 {
				if shared.TokenUsageFromBillableUsage(nil) != nil {
					c.Fatal("expected nil usage")
				}
				c.Check(nil, nil)
				return
			}
			input, err := jsonx.Parse(examples[name])
			if err != nil {
				c.Fatal(err)
			}
			c.Check(shared.TokenUsageFromBillableUsage(input.(*jsonx.Object)), nil)
		case "tokenUsageMeasurement":
			m, err := shared.TokenUsageMeasurement(o)
			c.Check(meteringMeasurementJSON(m), err)
		case "tokenUsage":
			c.Check(shared.TokenUsage(o), nil)
		case "requestOnlyUsageMeasurement":
			c.Check(meteringMeasurementJSON(shared.RequestOnlyUsageMeasurement()), nil)
		case "openAICacheTokensFromUsage":
			read, write := shared.OpenAICacheTokensFromUsage(c.Arg(0))
			c.Check(jsonx.NewObject(jsonx.M("cacheRead", jsonx.Float(read)), jsonx.M("cacheWrite", jsonx.Float(write))), nil)
		case "cachedTokenConventionFromTotals":
			verdict := shared.CachedTokenConventionFromTotals(meteringTotals(o))
			if verdict == "" {
				c.Check(nil, nil)
			} else {
				c.Check(verdict, nil)
			}
		case "foldsExclusiveCacheTokens":
			c.Check(shared.FoldsExclusiveCacheTokens(c.Arg(0).(bool), meteringTotals(testvec.Arg[*jsonx.Object](c, 1)), c.Arg(2).(string)))
		default:
			c.Fatal(c.Field("symbol"))
		}
	})
}
