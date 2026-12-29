package claudecode_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	tv "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	cc "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode"
	control "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	h "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/vendortest"
)

func TestVectors(t *testing.T) {
	platform.InitEnv(func(string) (string, bool) { return "", false })
	platform.InitFetch(func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		return nil, errors.New("unexpected platform fetch")
	}, platform.FetchOptions{})
	scenario := coretest.Scenario(coretest.Options{Pipelines: cc.Pipelines, CaptureLogs: cc.CaptureLogs})
	reg := control.Registration
	handlers := tv.Handlers{
		"constants":                      constants,
		"CLAUDE_CODE_DEFAULT_OPTIONS":    func(c *tv.Case) { c.Check(cc.DefaultOptions, nil) },
		"stagePorts":                     func(c *tv.Case) { c.Check(h.Ports(cc.TestSteps[h.Text(c.Raw, "symbol")]), nil) },
		"scenario-anthropicMessages":     scenario,
		"assertClaudeCodeUpstreamRecord": func(c *tv.Case) { c.Check(j.Undefined, cc.AssertUpstreamRecord(h.Record(c.JSArg(0).(*j.Object)))) },
		"assertClaudeCodeUpstreamState":  func(c *tv.Case) { c.Check(j.Undefined, shared.AssertUpstreamState(c.JSArg(0))) },
		"readClaudeCodeUpstreamState": func(c *tv.Case) {
			if len(c.Args()) == 0 {
				state := sampleState()
				got, err := shared.ReadUpstreamState(state)
				c.Check(got == state, err)
			} else {
				c.Check(shared.ReadUpstreamState(c.Arg(0)))
			}
		},
		"replaceSoleAccount": func(c *tv.Case) {
			state, patch := h.Arg(c, 0), h.Arg(c, 1)
			c.Check(shared.ReplaceSoleAccount(state, func(a *j.Object) *j.Object { out := a.ShallowCopy(); out.Assign(patch); return out }), nil)
		},
		"assertClaudeCodeQuotaSnapshot": func(c *tv.Case) { c.Check(j.Undefined, shared.AssertQuotaSnapshot(c.JSArg(0), tv.Arg[string](c, 1))) },
		"parseClaudeCodeQuotaHeaders": func(c *tv.Case) {
			c.Check(shared.ParseQuotaHeaders(coretest.Headers(c.Arg(0))))
		},
		"claudeCodeRateLimitedUntil": func(c *tv.Case) {
			snapshot, _ := c.Arg(0).(*j.Object)
			var models []string
			if m, ok := c.Arg(2).(string); ok {
				models = append(models, m)
			}
			c.Check(shared.RateLimitedUntil(snapshot, tv.Arg[j.Number](c, 1).Float64(), models...), nil)
		},
		"claudeCodeQuotaMetrics":        h.Metrics(func(v any) ([]s.MetricObservation, error) { return shared.QuotaMetrics(v.(*j.Object)) }),
		"claudeCodeProbeMetrics":        h.Metrics(func(v any) ([]s.MetricObservation, error) { return shared.ProbeMetrics(v.(*j.Object)), nil }),
		"resolveUpstreamMetricDisplays": displays,
		"aliasFromApiId":                func(c *tv.Case) { c.Check(cc.AliasFromAPIID(tv.Arg[string](c, 0)), nil) },
		"pricingForClaudeCodePublicModelId": func(c *tv.Case) {
			got := cc.PricingForPublicModelID(tv.Arg[string](c, 0))
			switch value := got.(type) {
			case cc.PrototypeMethod:
				got = j.NewObject(j.M("typeof", "function"))
			case *j.Object:
				if !value.Has("entries") {
					got = j.NewObject(j.M("typeof", "object"))
				}
			}
			c.Check(got, nil)
		},
		"generationFromCapabilities": func(c *tv.Case) {
			caps, _ := c.Arg(0).(*j.Object)
			if got := cc.GenerationFromCapabilities(caps); got != nil {
				c.Check(got, nil)
			} else {
				c.Check(j.Undefined, nil)
			}
		},
		"buildClaudeCodeCatalog": func(c *tv.Case) {
			options := h.Arg(c, 1)
			catalog := cc.BuildCatalog(h.Manual(c.Arg(0)), options)
			for _, model := range catalog {
				if model.Field("options") != options {
					c.Fatal("options were copied")
				}
			}
			c.Check(catalog, nil)
		},
		"buildClaudeCodeAuthorizeUrl": func(c *tv.Case) {
			o := h.Arg(c, 0)
			c.Diff("authorize_url", h.Text(c.Raw, "result"), cc.BuildAuthorizeURL(h.Text(o, "state"), h.Text(o, "codeChallenge"), h.Text(o, "kind")))
		},
		"addOAuthBeta": func(c *tv.Case) {
			headers, err := cc.TestAddOAuthBeta(coretest.Headers(c.Arg(0)))
			c.Check(coretest.Value(headers), err)
		},
		"claudeCodeSynthetic429": func(c *tv.Case) {
			coretest.Check(c, cc.Synthetic429(tv.Arg[string](c, 0), tv.Arg[string](c, 1), tv.Arg[j.Number](c, 2).Float64()), nil)
		},
		"claudeCodeSynthetic503":    func(c *tv.Case) { coretest.Check(c, cc.Synthetic503(tv.Arg[string](c, 0)), nil) },
		"mergeClaudeCodeUsageProbe": func(c *tv.Case) { c.Check(cc.MergeUsageProbe(h.Arg(c, 0), h.Arg(c, 1)), nil) },
		"claudeCodeUpstreamRegistration": func(c *tv.Case) {
			r := cc.Registration
			c.Check(j.NewObject(j.M("kind", r.Kind), j.M("catalogMode", string(r.CatalogMode)), j.M("pipelines", h.Runtime(r).Field("pipelines")), j.M("keys", registrationKeys(r))), nil)
		},
		"claudeCodeControlPlaneRegistration": func(c *tv.Case) {
			if reg.Runtime != cc.Registration {
				c.Fatal("runtime registration mismatch")
			}
			c.Check(j.NewObject(j.M("keys", registrationKeys(reg)), j.M("kind", reg.Kind)), nil)
		},
		"claudeCodeControlPlaneRegistration.normalizeConfig":      func(c *tv.Case) { c.Check(reg.NormalizeConfig(h.Record(h.Arg(c, 0)))) },
		"claudeCodeControlPlaneRegistration.mergeConfigPatch":     func(c *tv.Case) { c.Check(reg.MergeConfigPatch(c.Arg(0), c.Arg(1))) },
		"claudeCodeControlPlaneRegistration.validateCreateState":  func(c *tv.Case) { c.Check(reg.ValidateCreateState(c.Arg(0))) },
		"claudeCodeControlPlaneRegistration.normalizeImportState": func(c *tv.Case) { c.Check(reg.NormalizeImportState(c.Arg(0))) },
		"claudeCodeControlPlaneRegistration.serializeBlueprint":   func(c *tv.Case) { c.Check(reg.SerializeBlueprint(h.Arg(c, 0)), nil) },
		"claudeCodeControlPlaneRegistration.serializeRedacted":    func(c *tv.Case) { c.Check(reg.SerializeRedacted(base(), h.Record(h.Arg(c, 0)), nil)) },
		"claudeCodeControlPlaneRegistration.serializeFull":        func(c *tv.Case) { c.Check(reg.SerializeFull(base(), h.Record(h.Arg(c, 0)), nil)) },
		"controlPlaneRoutes":                withMock(routes),
		"acquireClaudeCodeAccessTokenLease": withMock(concurrent),
	}
	for _, name := range []string{
		"fetchClaudeCodeUsageProbe", "invalidateClaudeCodeAccessToken", "importClaudeCodeFromCallback",
		"fetchClaudeCodeIdentity", "importClaudeCodeFromCredentialsJson", "refreshClaudeCodeAccessToken",
		"persistClaudeCodeUsageProbe", "fetchClaudeCodeModelsList", "exchangeClaudeCodeAuthorizationCode",
		"logWarn", "runClaudeCodeScheduledTask", "importClaudeCodeFromSetupTokenCallback",
		"ensureClaudeCodeAccessToken", "detectClaudeCodeTerminalSentinel", "getClaudeCodeModels",
		"logInfo",
	} {
		handlers[name] = withMock(call)
	}
	tv.RunWith(t, tv.Options{Dir: "../claude-code/testdata/vectors", Markers: coretest.Markers}, handlers)
}

func constants(c *tv.Case) {
	values := map[string]any{"CLAUDE_CODE_AUTHORIZE_URL": cc.AuthorizeURL, "CLAUDE_CODE_OAUTH_TOKEN_URL": cc.OAuthTokenURL, "CLAUDE_CODE_REDIRECT_URI": cc.RedirectURI,
		"CLAUDE_CODE_OAUTH_SCOPE": cc.OAuthScope, "CLAUDE_CODE_OAUTH_SETUP_TOKEN_SCOPE": cc.SetupTokenScope, "CLAUDE_CODE_SETUP_TOKEN_EXPIRES_IN_SECONDS": cc.SetupTokenExpiresInSeconds,
		"CLAUDE_CODE_PROFILE_URL": cc.ProfileURL, "CLAUDE_CODE_USAGE_PROBE_URL": cc.UsageProbeURL}
	c.Check(values[h.Text(c.Raw, "name")], nil)
}

func sampleState() *j.Object {
	return j.NewObject(j.M("accounts", j.NewArray(j.NewObject(j.M("accountUuid", "one"), j.M("tokenKind", "oauth"), j.M("refreshToken", "synthetic"),
		j.M("state", "active"), j.M("stateUpdatedAt", "then"), j.M("accessToken", nil), j.M("quotaSnapshot", nil), j.M("usageProbeSnapshot", nil)))))
}

func registrationKeys(input any) *j.Array {
	keys := j.NewArray()
	v := reflect.ValueOf(input).Elem()
	for i := range v.NumField() {
		if !v.Field(i).IsZero() {
			name := v.Type().Field(i).Name
			keys.Append(strings.ToLower(name[:1]) + name[1:])
		}
	}
	return keys
}

func base() *j.Object {
	return j.NewObject(j.M("id", "up_c"), j.M("name", "C"), j.M("enabled", true), j.M("usage_refresh_interval_minutes", j.Int(0)), j.M("sort_order", j.Int(0)),
		j.M("created_at", "a"), j.M("updated_at", "b"), j.M("option_overrides", j.NewObject()), j.M("option_defaults", nil), j.M("disabled_public_model_ids", j.NewArray()),
		j.M("proxy_fallback_list", j.NewArray()), j.M("model_prefix", nil), j.M("hue", j.Int(210)))
}

func displays(c *tv.Case) {
	var samples []s.MetricSample
	for _, raw := range tv.Arg[*j.Array](c, 0).All() {
		o := raw.(*j.Object)
		samples = append(samples, s.MetricSample{MetricIdentity: h.Identity(o), Value: h.Float(o, "value"), Timestamp: h.Float(o, "timestamp")})
	}
	groups, err := shared.ResolveUpstreamMetricDisplays(samples, h.DisplayOptions(h.Arg(c, 1)))
	out := j.NewArray()
	for _, g := range groups {
		d := g.Display
		display := j.NewObject(j.M("name", d.Name), j.M("labelKey", tv.Normalize(d.LabelKey)))
		if d.LabelValues != nil {
			display.Set("labelValues", d.LabelValues)
		}
		if d.AxisPriority != s.SubscriptionQuotaPriority {
			display.Set("unit", d.Unit)
		}
		display.Set("axisPriority", j.Int(int64(d.AxisPriority)))
		display.Set("windowSeconds", tv.Normalize(d.WindowSeconds))
		display.Set("emptyValue", tv.Normalize(d.EmptyValue))
		display.Set("form", d.Form)
		display.Set("unit", d.Unit)
		id := j.NewObject(j.M("name", g.Identity.Name), j.M("labels", g.Identity.Labels))
		out.Append(j.NewObject(j.M("identity", id), j.M("display", display), j.M("displayOf30", j.Float(d.ToDisplayValue(30)))))
	}
	c.Check(out, err)
}
