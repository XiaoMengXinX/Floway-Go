package ollama_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	t "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	h "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/vendortest"
	v "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/ollama"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/ollama/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/ollama/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx/zodtest"
)

func TestVectors(test *testing.T) {
	scenario := coretest.Scenario(coretest.Options{Pipelines: v.Pipelines})
	calls := h.Calls(invoke)
	handlers := t.Handlers{
		"constants":                     constants,
		"OLLAMA_DEFAULT_OPTIONS":        func(c *t.Case) { c.Check(v.DefaultOptions, nil) },
		"stagePorts":                    func(c *t.Case) { c.Check(h.Ports(v.TestSteps[h.Text(c.Raw, "symbol")]), nil) },
		"parseOllamaUpstreamConfig":     func(c *t.Case) { c.Check(v.ParseConfig(c.Arg(0))) },
		"parseOllamaConfigFromSnapshot": func(c *t.Case) { c.Check(v.ConfigFromSnapshot(h.Snapshot(h.Arg(c, 0)))) },
		"assertOllamaUpstreamRecord":    h.AssertRecord(v.AssertRecord),
		"readOllamaUpstreamState":       func(c *t.Case) { c.Check(v.ReadUpstreamState(c.JSArg(0))) },
		"isOllamaUsageProbeDue":         func(c *t.Case) { c.Check(v.IsUsageProbeDue(h.Arg(c, 0), t.Arg[j.Number](c, 1).Float64()), nil) },
		"isOllamaAccountProbeDue":       func(c *t.Case) { c.Check(v.IsAccountProbeDue(h.Arg(c, 0), t.Arg[j.Number](c, 1).Float64(), nil), nil) },
		"ollamaMetrics":                 h.Metrics(shared.Metrics),
		"resolveUpstreamMetricDisplays": h.Displays(shared.ResolveMetricDisplays),
		"normalizeConfig":               func(c *t.Case) { c.Check(cp.Registration.NormalizeConfig(h.Record(h.Arg(c, 0)))) },
		"ollamaConfigSchema":            zodtest.SafeParse(cp.ConfigSchema),
		"serializeRedacted":             h.Serialize(cp.Registration.SerializeRedacted),
		"serializeFull":                 h.Serialize(cp.Registration.SerializeFull),
		"serializeBlueprint":            func(c *t.Case) { c.Check(cp.Registration.SerializeBlueprint(h.Arg(c, 0)), nil) },
		"route-usage":                   h.Route(cp.NewRoutes),
		"scenario-arm-probes":           scenario,
		"calls-getOllamaModels":         calls,
		"calls-runOllamaScheduledTask":  calls,
		"calls-refreshOllamaUsageProbe": calls,
		"calls-refreshOllamaAccount":    calls,
		"calls-fetchOllamaCatalog":      calls,
		"calls-fetchOllamaAccount":      calls,
		"ollamaManualModelsSchema":      zodtest.SafeParse(cp.ManualModelsSchema),
		"readOllamaAccountUsage":        func(c *t.Case) { c.Check(shared.ReadAccountUsage(c.JSArg(0))) },
		"emptyOllamaUpstreamState":      func(c *t.Case) { c.Check(v.EmptyUpstreamState(), nil) },
		"assertOllamaUpstreamState":     func(c *t.Case) { c.Check(j.Undefined, v.AssertUpstreamState(c.JSArg(0))) },
		"validateOllamaManualModels":    func(c *t.Case) { c.Check(v.ValidateManualModels(c.Arg(0))) },
		"projectOllamaManualModels":     func(c *t.Case) { c.Check(v.ProjectManualModels(h.Record(h.Arg(c, 0)), h.Manual(c.Arg(1)))) },
		"sameRemoteConnection": func(c *t.Case) {
			c.Check(v.Registration.SameRemoteConnection(h.Record(h.Arg(c, 0)), h.Record(h.Arg(c, 1))))
		},
		"isOllamaUsageEnabled":    func(c *t.Case) { c.Check(v.IsUsageEnabled(h.Arg(c, 0)), nil) },
		"pricingForOllamaModelId": func(c *t.Case) { c.Check(v.PricingForModelID(t.Arg[string](c, 0)), nil) },
		"generationFromOllamaRaw": func(c *t.Case) {
			raw := v.RawModel{}
			for _, item := range h.Arg(c, 0).Field("capabilities").(*t.Set).Items {
				raw.Capabilities = append(raw.Capabilities, item.(string))
			}
			if g := v.GenerationFromRaw(raw); g != nil {
				c.Check(g, nil)
			} else {
				c.Check(j.Undefined, nil)
			}
		},
	}
	for op := range v.Pipelines {
		handlers["scenario-"+string(op)] = scenario
	}
	handlers["scenario-openaiAudioTranscriptions"] = func(c *t.Case) {
		// One coretest placeholder binds the generated boundary in the header and every part.
		for _, turn := range h.Array(c.Raw, "turns").All() {
			expect := h.Obj(turn.(*j.Object), "expect")
			for _, req := range h.Array(expect, "requests").All() {
				request := req.(*j.Object)
				for _, line := range h.Array(request, "headers").All() {
					pair := line.(*j.Array)
					if pair.At(0) != "content-type" {
						continue
					}
					prefix, boundary, ok := strings.Cut(pair.At(1).(string), "boundary=")
					if !ok {
						continue
					}
					pair.Set(1, prefix+"boundary=<random:1>")
					body := h.Obj(request, "body")
					body.Set("$utf8", strings.ReplaceAll(h.Text(body, "$utf8"), "--"+boundary, "--<random:1>"))
				}
			}
		}
		scenario(c)
	}
	handlers["scenario-decision"] = coretest.Scenario(coretest.Options{Pipelines: v.Pipelines, DecodePayload: func(_ string, payload *j.Object) (any, error) {
		_, req, err := decision.ParseRequest(decision.Protocol(h.Text(payload, "sourceProtocol")), payload.Field("raw"))
		return req, err
	}})
	t.RunWith(test, h.Options("testdata/vectors"), handlers)
}

func constants(c *t.Case) {
	switch c.Field("name") {
	case "ollamaUpstreamRegistration":
		c.Check(h.Runtime(v.Registration), nil)
	case "ollamaControlPlaneRegistration":
		c.Check(h.Control(cp.Registration), nil)
	case "OLLAMA_USAGE_PROBE_MIN_INTERVAL_MS":
		c.Check(v.UsageProbeMinIntervalMS, nil)
	case "OLLAMA_ACCOUNT_PROBE_MIN_INTERVAL_MS":
		c.Check(v.AccountProbeMinIntervalMS, nil)
	case "OLLAMA_ACCOUNT_FAILURE_COOLDOWN_MS":
		c.Check(v.AccountFailureCooldownMS, nil)
	default:
		c.Fatal("unexpected constant")
	}
}

func invoke(ctx context.Context, f *h.Fixture, call string, in *j.Object) (any, error) {
	id, config := h.Text(in, "upstreamId"), h.Obj(in, "config")
	switch call {
	case "getOllamaModels":
		return v.GetModels(ctx, h.Record(h.Obj(in, "record")), core.ModelsRequest{Fetcher: f.Fetch, ManualModels: h.Manual(in.Field("manualModels"))})
	case "runOllamaScheduledTask":
		return j.Undefined, v.RunScheduledTask(ctx, h.Record(h.Obj(in, "record")), f.ScheduledTask())
	case "refreshOllamaUsageProbe":
		return v.RefreshUsageProbe(ctx, id, config, f.Fetch, f.Repo(), h.Version(in))
	case "refreshOllamaAccount":
		return v.RefreshAccount(ctx, id, config, f.Fetch, f.Repo(), h.Version(in))
	case "isOllamaAccountProbeDue":
		return v.IsAccountProbeDue(h.Obj(in, "state"), h.Float(in, "now"), h.Snapshot(h.Obj(in, "upstream"))), nil
	case "fetchOllamaAccount":
		return v.FetchAccount(ctx, config, f.Fetch)
	case "fetchOllamaCatalog":
		models, err := v.FetchCatalog(ctx, config, f.Fetch)
		if err != nil {
			return nil, err
		}
		data := j.NewArray()
		for _, model := range models {
			caps := &t.Set{}
			for _, name := range model.Capabilities {
				caps.Items = append(caps.Items, name)
			}
			row := j.NewObject(j.M("id", model.ID), j.M("capabilities", caps))
			if model.ModifiedAt != nil {
				row.Set("modifiedAt", j.Int(*model.ModifiedAt))
			}
			if model.ContextLength != nil {
				row.Set("contextLength", j.Float(*model.ContextLength))
			}
			data.Append(row)
		}
		return j.NewObject(j.M("data", data)), nil
	}
	return nil, fmt.Errorf("unknown call %s", call)
}
