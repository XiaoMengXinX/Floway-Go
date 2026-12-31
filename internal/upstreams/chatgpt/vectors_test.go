package chatgpt_test

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	t "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	g "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt"
	sh "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt/shared"
	ct "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	v "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/vendortest"
)

func arg(c *t.Case, i int) *j.Object { a, _ := c.Arg(i).(*j.Object); return a }
func str(c *t.Case, i int) string    { return t.Arg[string](c, i) }
func symbol(c *t.Case) string        { return v.Text(c.Raw, "symbol") }

func fixed(c *t.Case, run func(*testing.T)) {
	synctest.Test(c.TB.(*testing.T), func(tb *testing.T) {
		time.Sleep(time.Until(time.UnixMilli(1800000000000)))
		run(tb)
	})
}

func TestVectors(tb *testing.T) {
	defer g.SetRandomUUID(func() string { return "11111111-2222-4333-8444-555555555555" })()
	handlers := t.Handlers{
		"isObject":          func(c *t.Case) { c.Check(sh.IsObject(c.Arg(0)), nil) },
		"isUnsafeObjectKey": func(c *t.Case) { c.Check(sh.UnsafeKey(str(c, 0)), nil) },
		"assertAllowedObjectKeys": func(c *t.Case) {
			var keys []string
			for _, k := range t.Arg[*j.Array](c, 2).All() {
				keys = append(keys, k.(string))
			}
			c.Check(sh.AllowedObject(c.JSArg(0), str(c, 1), keys))
		},
		"assertStringOrNull":         func(c *t.Case) { c.Check(j.Undefined, sh.AssertStringOrNull(c.Arg(0), str(c, 1))) },
		"optionalString":             func(c *t.Case) { c.Check(sh.OptionalString(c.Arg(0), str(c, 1))) },
		"requireObject":              func(c *t.Case) { c.Check(sh.RequireObject(c.Arg(0), str(c, 1))) },
		"requireString":              func(c *t.Case) { c.Check(sh.RequireString(c.Arg(0), str(c, 1))) },
		"assertChatGPTUpstreamState": func(c *t.Case) { c.Check(j.Undefined, sh.AssertState(c.JSArg(0))) },
		"readChatGPTUpstreamState": func(c *t.Case) {
			if len(c.Args()) != 0 {
				c.Check(sh.ReadState(c.JSArg(0)))
				return
			}
			data, err := g.ImportManual(j.NewObject(j.M("access_token", "test")))
			if err != nil {
				c.Fatal(err)
			}
			raw := v.Obj(data, "state")
			got, err := sh.ReadState(raw)
			if err != nil {
				c.Fatal(err)
			}
			a, b := sh.Account(raw), sh.Account(got)
			c.Check(j.NewObject(j.M("sameState", raw == got), j.M("sameAccount", a == b), j.M("sameToken", a.Field("accessToken") == b.Field("accessToken"))), nil)
		},
		"findChatGPTAccountIndex": func(c *t.Case) { c.Check(sh.FindAccountIndex(arg(c, 0), c.Arg(1)), nil) },
		"replaceChatGPTAccount":   func(c *t.Case) { c.Check(sh.ReplaceAccount(arg(c, 0), t.IntArg(c, 1), arg(c, 2)), nil) },
		"chatgptMetrics": func(c *t.Case) {
			var metricLimit *string
			if limit, ok := c.Arg(1).(string); ok {
				metricLimit = &limit
			}
			v.Metrics(func(raw any) ([]s.MetricObservation, error) { return sh.Metrics(raw.(*j.Object), metricLimit), nil })(c)
		},
		"resolveUpstreamMetricDisplays": displays,
		"assertChatGPTUpstreamConfig":   func(c *t.Case) { _, err := g.ParseConfig(c.JSArg(0)); c.Check(j.Undefined, err) },
		"assertChatGPTUpstreamRecord":   func(c *t.Case) { c.Check(j.Undefined, g.AssertRecord(v.Record(arg(c, 0)))) },
		"patchChatGPTIdentityMetadata":  func(c *t.Case) { c.Check(g.PatchIdentityMetadata(arg(c, 0), c.JSArg(1))) },
		"parseChatGPTTokenClaims": func(c *t.Case) {
			label, ok := c.Arg(1).(string)
			if !ok {
				label = "token"
			}
			c.Check(g.ParseTokenClaims(str(c, 0), label))
		},
		"tryParseChatGPTAccessTokenClaims": func(c *t.Case) { c.Check(g.TryParseAccessTokenClaims(str(c, 0)), nil) },
		"parseChatGPTIdTokenPlanType":      func(c *t.Case) { c.Check(g.ParseIDTokenPlanType(str(c, 0))) },
		"normalizeChatGPTCredential":       func(c *t.Case) { c.Check(g.NormalizeCredential(arg(c, 0))) },
		"parseSourceExpiry": func(c *t.Case) {
			where, ok := c.Arg(1).(string)
			if !ok {
				where = "expires_at"
			}
			c.Check(g.ParseSourceExpiryIn(c.Arg(0), where, time.FixedZone("UTC+8", 8*3600)))
		},
		"previewChatGPTJson": func(c *t.Case) { c.Check(g.PreviewJSON(str(c, 0))) },
		"buildChatGPTAuthorizeUrl": func(c *t.Case) {
			o := arg(c, 0)
			c.Diff("url", v.Text(c.Raw, "result"), g.BuildAuthorizeURL(v.Text(o, "state"), v.Text(o, "codeChallenge")))
		},
		"chatgptTokenExpiresAt": func(c *t.Case) {
			fixed(c, func(*testing.T) { c.Check(g.TokenExpiresAt(t.Arg[j.Number](c, 0).Float64()), nil) })
		},
		"chatgptPlanObservation": func(c *t.Case) { c.Check(g.PlanObservation(arg(c, 0)), nil) },
		"isChatGPTAccessTokenUsable": func(c *t.Case) {
			fixed(c, func(*testing.T) { c.Check(g.AccessTokenUsable(arg(c, 0), c.Arg(1) == true), nil) })
		},
		"chatgptQuotaActiveLimitKey": func(c *t.Case) {
			got, err := g.ActiveLimitKey(arg(c, 0))
			c.Check(got, err)
		},
		"hasChatGPTQuotaReading": func(c *t.Case) { c.Check(g.HasQuotaReading(arg(c, 0)), nil) },
		"parseChatGPTQuotaHeaders": func(c *t.Case) {
			c.Check(g.ParseQuotaHeaders(ct.Headers(c.Arg(0)), time.UnixMilli(1800000000000), arg(c, 1).Field("isRateLimited") == true))
		},
		"parseChatGPTQuotaEvent":            func(c *t.Case) { c.Check(g.ParseQuotaEvent(arg(c, 0), time.UnixMilli(1800000000000))) },
		"parseChatGPTUsage":                 func(c *t.Case) { c.Check(g.ParseUsage(c.Arg(0), time.UnixMilli(1800000000000))) },
		"parseChatGPTRateLimitResetCredits": func(c *t.Case) { c.Check(g.ParseResetCredits(c.Arg(0))) },
		"parseChatGPTRateLimitResetOutcome": func(c *t.Case) { c.Check(g.ParseResetOutcome(c.Arg(0))) },
		"chatgptRawToUpstreamModel":         func(c *t.Case) { c.Check(g.RawToModel(arg(c, 0), arg(c, 1))) },
		"chatgptImageUpstreamModel":         func(c *t.Case) { c.Check(g.ImageModel(arg(c, 0)), nil) },
		"chatgptModelUsesResponsesLite":     func(c *t.Case) { c.Check(g.ModelUsesResponsesLite(arg(c, 0))) },
		"chatgptPlanSupportsImages":         func(c *t.Case) { c.Check(g.PlanSupportsImages(c.Arg(0)), nil) },
		"pricingForChatGPTPublicModelId":    func(c *t.Case) { c.Check(g.PricingForModelID(str(c, 0)), nil) },
		"GPT_IMAGE_2_PRICING":               func(c *t.Case) { c.Check(g.ImagePricing, nil) },
		"CHATGPT_DEFAULT_OPTIONS": func(c *t.Case) {
			c.Check(g.DefaultOptions, nil)
			c.Diff("registration defaults", c.Raw.Field("result"), g.Registration.DefaultOptions)
		},
		"constants": constants,
	}
	for _, name := range []string{
		"importChatGPTFromManual",
		"importChatGPTFromJson",
		"importChatGPTFromCallback",
		"refreshChatGPTAccessToken",
		"exchangeChatGPTAuthorizationCode",
		"ensureChatGPTAccessToken",
		"invalidateChatGPTAccessToken",
		"persistChatGPTTerminalState",
		"persistChatGPTRefreshFailure",
		"persistChatGPTRefreshTokenRotation",
		"putChatGPTQuota",
		"getChatGPTQuota",
		"clearChatGPTQuota",
		"runChatGPTScheduledTask",
		"getChatGPTModels",
		"fetchChatGPTCatalog",
		"fetchChatGPTRateLimitResetCredits",
		"consumeChatGPTRateLimitResetCredit",
	} {
		handlers[name] = calls
	}
	pipelineHandlers(handlers)
	controlHandlers(handlers)
	t.RunWith(tb, t.Options{Markers: ct.Markers}, handlers)
}

func displays(c *t.Case) {
	var samples []s.MetricSample
	for _, raw := range t.Arg[*j.Array](c, 0).All() {
		o := raw.(*j.Object)
		samples = append(samples, s.MetricSample{MetricIdentity: v.Identity(o), Timestamp: v.Float(o, "timestamp"), Value: v.Float(o, "value")})
	}
	series, err := sh.ResolveMetricDisplays(samples, v.DisplayOptions(arg(c, 1)))
	out := j.NewArray()
	for _, group := range series {
		d := group.Display
		display := v.Display(&d).(*j.Object)
		display.Delete("toDisplayValue")
		if d.LabelValues != nil {
			display.Set("labelValues", d.LabelValues)
		}
		id := j.NewObject(j.M("name", group.Identity.Name), j.M("labels", group.Identity.Labels))
		out.Append(j.NewObject(j.M("identity", id), j.M("count", j.Int(int64(len(group.Samples)))), j.M("display", display), j.M("displayOf30", j.Float(d.ToDisplayValue(30)))))
	}
	c.Check(t.AnyOrder(out), err)
}

func constants(c *t.Case) {
	all := map[string]string{
		"CLIENT_ID":                             g.ClientID,
		"AUTHORIZE_URL":                         g.AuthorizeURL,
		"OAUTH_TOKEN_URL":                       g.OAuthTokenURL,
		"REDIRECT_URI":                          g.RedirectURI,
		"OAUTH_SCOPE":                           g.OAuthScope,
		"OAUTH_USER_AGENT":                      g.OAuthUserAgent,
		"BACKEND_BASE":                          g.BackendBase,
		"OPENAI_RESPONSES_PATH":                 g.ResponsesPath,
		"ALPHA_SEARCH_PATH":                     g.AlphaSearchPath,
		"OPENAI_RESPONSES_COMPACT_PATH":         g.CompactPath,
		"MODELS_PATH":                           g.ModelsPath,
		"RATE_LIMIT_RESET_CREDITS_PATH":         g.ResetPath,
		"RATE_LIMIT_RESET_CREDITS_CONSUME_PATH": g.ConsumePath,
		"IMAGE_MODEL_ID":                        g.ImageModelID,
		"OPENAI_IMAGES_GENERATIONS_PATH":        g.GenerationsPath,
		"OPENAI_IMAGES_EDITS_PATH":              g.EditsPath,
		"CLI_VERSION":                           g.CLIVersion,
		"RESPONSES_LITE_HEADER":                 g.LiteHeader,
		"RESPONSES_LITE_CLIENT_METADATA_KEY":    g.LiteMetadataKey,
		"OPENAI_RESPONSES_WEBSOCKET_BETA":       g.WebSocketBeta,
		"WEBSOCKET_MAX_MESSAGE_BYTES_HEADER":    g.MaxMessageBytesHeader,
		"ORIGINATOR":                            g.Originator,
		"USER_AGENT":                            g.UserAgent,
	}
	c.Check(all[strings.TrimPrefix(symbol(c), "CHATGPT_")], nil)
}
