package kimicode_test

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	t "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	h "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/vendortest"
	v "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/kimicode"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/kimicode/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/kimicode/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx/zodtest"
)

func TestVectors(test *testing.T) {
	scenario := coretest.Scenario(coretest.Options{Pipelines: v.Pipelines})
	calls := h.Calls(invoke)
	handlers := t.Handlers{
		"constants":                         constants,
		"KIMI_CODE_DEFAULT_OPTIONS":         func(c *t.Case) { c.Check(v.DefaultOptions, nil) },
		"stagePorts":                        func(c *t.Case) { c.Check(h.Ports(v.TestSteps[h.Text(c.Raw, "symbol")]), nil) },
		"parseKimiCodeUpstreamConfig":       func(c *t.Case) { c.Check(v.ParseConfig(c.Arg(0))) },
		"parseKimiCodeConfigFromSnapshot":   func(c *t.Case) { c.Check(v.ConfigFromSnapshot(h.Snapshot(h.Arg(c, 0)))) },
		"assertKimiCodeUpstreamRecord":      h.AssertRecord(v.AssertRecord),
		"readKimiCodeUpstreamState":         func(c *t.Case) { c.Check(shared.ReadUpstreamState(c.Arg(0))) },
		"isKimiCodeUsageProbeDue":           func(c *t.Case) { c.Check(v.IsUsageProbeDue(h.Arg(c, 0), t.Arg[j.Number](c, 1).Float64()), nil) },
		"isKimiCodeAccountProbeDue":         func(c *t.Case) { c.Check(v.IsAccountProbeDue(h.Arg(c, 0), t.Arg[j.Number](c, 1).Float64()), nil) },
		"kimiCodeMetrics":                   h.Metrics(shared.Metrics),
		"resolveUpstreamMetricDisplays":     h.Displays(shared.ResolveMetricDisplays),
		"normalizeConfig":                   func(c *t.Case) { c.Check(cp.Registration.NormalizeConfig(h.Record(h.Arg(c, 0)))) },
		"kimiCodeConfigSchema":              zodtest.SafeParse(cp.ConfigSchema),
		"serializeRedacted":                 h.Serialize(cp.Registration.SerializeRedacted),
		"serializeFull":                     h.Serialize(cp.Registration.SerializeFull),
		"serializeBlueprint":                func(c *t.Case) { c.Check(cp.Registration.SerializeBlueprint(h.Arg(c, 0)), nil) },
		"route-usage":                       h.Route(cp.NewRoutes),
		"scenario-arm-probes":               scenario,
		"calls-getKimiCodeModels":           calls,
		"calls-runKimiCodeScheduledTask":    calls,
		"calls-refreshKimiCodeUsageProbe":   calls,
		"calls-refreshKimiCodeAccountProbe": calls,
		"calls-kimiCodeFetch":               calls,
		"calls-readKimiCodeJson":            calls,
		"kimiCodeUrl":                       func(c *t.Case) { c.Check(v.URL(h.Arg(c, 0), t.Arg[string](c, 1)), nil) },
		"kimiCodeStateSurvivesConfigChange": func(c *t.Case) { c.Check(v.StateSurvivesConfigChange(c.Arg(0), c.Arg(1))) },
		"stateSurvivesConfigChange":         func(c *t.Case) { c.Check(cp.Registration.StateSurvivesConfigChange(c.Arg(0), c.Arg(1))) },
		"validation-object":                 func(c *t.Case) { c.Check(shared.Object(c.Arg(0), t.Arg[string](c, 1))) },
		"validation-number":                 func(c *t.Case) { c.Check(shared.Number(c.Arg(0), t.Arg[string](c, 1))) },
		"validation-string":                 func(c *t.Case) { c.Check(shared.String(c.Arg(0), t.Arg[string](c, 1), c.Arg(2) == true)) },
		"validation-timestamp":              func(c *t.Case) { c.Check(shared.Timestamp(c.Arg(0), t.Arg[string](c, 1))) },
		"readKimiCodeAccount":               func(c *t.Case) { c.Check(shared.ReadAccount(c.Arg(0))) },
		"readKimiCodeUsage":                 func(c *t.Case) { c.Check(shared.ReadUsage(c.Arg(0))) },
		"KIMI_CODE_WINDOW_SECONDS": func(c *t.Case) {
			o := j.NewObject()
			for _, key := range []string{"five_hour", "weekly", "monthly"} {
				o.Set(key, t.Normalize(shared.WindowSeconds[key]))
			}
			c.Check(o, nil)
		},
		"resolveUpstreamMetricDisplay": func(c *t.Case) {
			c.Check(h.Display(shared.ResolveMetricDisplay(h.Identity(h.Arg(c, 0)), h.DisplayOptions(h.Arg(c, 1)))), nil)
		},
		"pricingForKimiCodePublicModelId": func(c *t.Case) { c.Check(v.PricingForPublicModelID(t.Arg[string](c, 0)), nil) },
		"parseKimiCodeModelName": func(c *t.Case) {
			name := v.ParseModelName(t.Arg[string](c, 0))
			if name == nil {
				c.Check(nil, nil)
				return
			}
			o := j.NewObject(j.M("version", name.Version))
			if name.Family != "" {
				o.Set("family", name.Family)
			}
			c.Check(o, nil)
		},
		"publicKimiCodeModelId": func(c *t.Case) {
			id := v.PublicModelID(t.Arg[string](c, 0), t.Arg[string](c, 1))
			if id == "" {
				c.Check(nil, nil)
			} else {
				c.Check(id, nil)
			}
		},
		"kimiCodeModelLabel": func(c *t.Case) { c.Check(v.ModelLabel(t.Arg[string](c, 0))) },
		"selectKimiCodeModel": func(c *t.Case) {
			got, err := v.SelectModel(h.Arg(c, 0), c.Arg(1) == true)
			c.Check(selection(got), err)
		},
		"selectKimiCodeMessagesModel": func(c *t.Case) { c.Check(choice(v.SelectMessagesModel(h.Arg(c, 0), c.Arg(1))), nil) },
		"selectKimiCodeOpenAIModel":   func(c *t.Case) { c.Check(choice(v.SelectOpenAIModel(h.Arg(c, 0), c.Arg(1))), nil) },
	}
	for op := range v.Pipelines {
		handlers["scenario-"+string(op)] = scenario
	}

	t.RunWith(test, h.Options("../kimi-code/testdata/vectors"), handlers)
}

func constants(c *t.Case) {
	switch c.Field("name") {
	case "kimiCodeUpstreamRegistration":
		c.Check(h.Runtime(v.Registration), nil)
	case "kimiCodeControlPlaneRegistration":
		c.Check(h.Control(cp.Registration), nil)

	default:
		c.Fatal("unexpected constant")
	}
}

func selection(s *v.Selection) any {
	if s == nil {
		return j.Undefined
	}
	return j.NewObject(j.M("modelId", s.ModelID), j.M("lane", s.Lane))
}

func choice(s *v.Selection, err error) any {
	if err != nil {
		return j.NewObject(j.M("ok", false), j.M("error", err.Error()))
	}
	return j.NewObject(j.M("ok", true), j.M("value", selection(s)))
}

func invoke(ctx context.Context, f *h.Fixture, call string, in *j.Object) (any, error) {
	id, config := h.Text(in, "upstreamId"), h.Obj(in, "config")
	switch call {
	case "getKimiCodeModels":
		return v.TestGetModels(ctx, h.Record(h.Obj(in, "record")), core.ModelsRequest{Fetcher: f.Fetch, ManualModels: h.Manual(in.Field("manualModels"))}, f.Warn)
	case "runKimiCodeScheduledTask":
		return j.Undefined, v.RunScheduledTask(ctx, h.Record(h.Obj(in, "record")), f.ScheduledTask())
	case "refreshKimiCodeUsageProbe":
		return v.RefreshUsageProbe(ctx, id, config, f.Fetch, f.Repo(), h.Version(in))
	case "refreshKimiCodeAccountProbe":
		return v.RefreshAccountProbe(ctx, id, config, f.Fetch, f.Repo(), h.Version(in))
	case "kimiCodeFetch":
		init := httpx.FetchInit{Method: h.Text(in, "method"), Headers: h.Lines(in)}
		if body, ok := in.String("body"); ok {
			init.Body = httpx.TextBody(body)
		}
		response, err := v.Fetch(ctx, config, h.Text(in, "path"), init, f.Fetch)
		if err != nil {
			return nil, err
		}
		if response.Body != nil {
			_, _ = io.Copy(io.Discard, response.Body)
			response.Body.Close()
		}
		return response.Status, nil
	case "readKimiCodeJson":
		return v.ReadJSON(&httpx.Response{Status: int(h.Float(in, "status")), Body: io.NopCloser(strings.NewReader(h.Text(in, "body")))}, h.Text(in, "path"))
	}
	return nil, fmt.Errorf("unknown call %s", call)
}
