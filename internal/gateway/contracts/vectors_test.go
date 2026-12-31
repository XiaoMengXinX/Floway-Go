package contracts_test

import (
	"errors"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/collation"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx/zodtest"
)

func object(v any) *jsonx.Object {
	o, _ := v.(*jsonx.Object)
	return o
}

func text(c *testvec.Case, i int) string { return testvec.Arg[string](c, i) }

func number(c *testvec.Case, i int) float64 { return testvec.Arg[jsonx.Number](c, i).Float64() }

func texts(v any) []string {
	array := v.(*jsonx.Array)
	list := make([]string, array.Len())
	for i, item := range array.All() {
		list[i] = item.(string)
	}
	return list
}

func pointer[T any](v any) *T {
	typed, ok := v.(T)
	if !ok {
		return nil
	}
	return &typed
}

func float(v any) *float64 {
	n, ok := v.(jsonx.Number)
	if !ok {
		return nil
	}
	return new(n.Float64())
}

// overrides converts settings that have not been validated.
func overrides(o *jsonx.Object) contracts.ClientSettingsOverrides {
	result := contracts.ClientSettingsOverrides{
		OpenAIChatCompletionsReasoningTextField:             pointer[string](o.Field("openaiChatCompletionsReasoningTextField")),
		OpenAIChatCompletionsRoundTripSidecar:               pointer[string](o.Field("openaiChatCompletionsRoundTripSidecar")),
		OpenAIChatCompletionsNormalizeSameProtocolReasoning: pointer[bool](o.Field("openaiChatCompletionsNormalizeSameProtocolReasoning")),

		RandomizeUpstreams:           pointer[bool](o.Field("randomizeUpstreams")),
		StreamItemSerialization:      pointer[string](o.Field("streamItemSerialization")),
		OpenAIResponsesPingKeepAlive: pointer[bool](o.Field("openaiResponsesPingKeepAlive")),
		AnthropicMessagesCacheTTL:    pointer[string](o.Field("anthropicMessagesCacheTtl")),
	}
	if seconds, ok := jsonx.ReadSafeInteger(o.Field("openaiResponsesRetentionSeconds")); ok {
		result.OpenAIResponsesRetentionSeconds = &seconds
	}
	if patterns, ok := o.Array("anthropicMessagesSafeguardsModels"); ok {
		result.AnthropicMessagesSafeguardsModels = texts(patterns)
	}
	if patterns, ok := o.Array("codexAutoApprovalModels"); ok {
		result.CodexAutoApprovalModels = texts(patterns)
	}
	if early, ok := o.Object("earlyStreamResponse"); ok {
		result.EarlyStreamResponse = &contracts.EarlyStreamOverride{}
		result.EarlyStreamResponse.All, _ = early.Bool("value")
		if protocols, ok := early.Object("protocols"); ok {
			result.EarlyStreamResponse.PerProtocol = map[contracts.StreamingHTTPProtocol]bool{}
			for protocol, value := range protocols.All() {
				result.EarlyStreamResponse.PerProtocol[contracts.StreamingHTTPProtocol(protocol)] = value.(bool)
			}
		}
	}
	return result
}

func usageRecord(o *jsonx.Object) *contracts.UsageRecord {
	record := &contracts.UsageRecord{}
	metrics, _ := o.Array("metrics")
	for _, raw := range metrics.All() {
		row := contracts.UsageMetricRecord{UnitPrice: pointer[string](object(raw).Field("unitPrice"))}
		row.Metric, _ = object(raw).String("metric")
		row.Quantity = object(raw).Field("quantity")
		record.Metrics = append(record.Metrics, row)
	}
	return record
}

func fromRows(rows []contracts.UsageMetricRecord) *jsonx.Array {
	array := jsonx.NewArray()
	for _, row := range rows {
		array.Append(jsonx.NewObject(jsonx.M("metric", row.Metric), jsonx.M("quantity", row.Quantity),
			jsonx.M("unitPrice", testvec.Normalize(row.UnitPrice))))
	}
	return array
}

func constant(c *testvec.Case) any {
	switch c.Raw.Field("name") {
	case "ALIAS_RULE_BADGE_FIELDS":
		return contracts.AliasRuleBadgeFields
	case "CUSTOM_API_KEY_MAX_LENGTH":
		return contracts.CustomAPIKeyMaxLength
	case "KEY_SOURCES":
		return contracts.KeySources
	case "ANTHROPIC_MESSAGES_CACHE_TTL_VALUES":
		return contracts.AnthropicMessagesCacheTTLValues
	case "CLIENT_SETTINGS_OVERRIDE_SCOPES":
		return contracts.ClientSettingsOverrideScopes
	case "DEFAULT_CODEX_AUTO_APPROVAL_PATTERN":
		return contracts.DefaultCodexAutoApprovalPattern
	case "OPENAI_RESPONSES_RETENTION_MAX_SECONDS":
		return contracts.OpenAIResponsesRetentionMaxSeconds
	case "OPENAI_RESPONSES_RETENTION_MIN_SECONDS":
		return contracts.OpenAIResponsesRetentionMinSeconds
	case "OPENAI_RESPONSES_RETENTION_STEP_SECONDS":
		return contracts.OpenAIResponsesRetentionStepSeconds
	case "STREAMING_HTTP_PROTOCOLS":
		return contracts.StreamingHTTPProtocols
	case "STREAM_ITEM_SERIALIZATION_VALUES":
		return contracts.StreamItemSerializationValues
	case "PUBLIC_DATA_PLANE_ROUTES":
		routes := jsonx.NewObject()
		for _, route := range contracts.PublicDataPlaneRoutes {
			routes.Set(route.ID, jsonx.NewObject(jsonx.M("method", route.Method), jsonx.M("paths", testvec.Normalize(route.Paths))))
		}
		return routes
	case "GATEWAY_EXACT_PATHS":
		return contracts.GatewayExactPaths
	case "GATEWAY_PATH_PREFIXES":
		return contracts.GatewayPathPrefixes
	case "VITE_PROXIED_GATEWAY_PATHS":
		return contracts.ViteProxiedGatewayPaths
	case "METRICS_HOUR_MS":
		return contracts.MetricsHourMS
	case "metricsBucketGranularities":
		return contracts.MetricsBucketGranularities
	case "metricsHourBucketSizes":
		sizes := jsonx.NewObject()
		for _, size := range contracts.MetricsHourBucketSizes {
			sizes.Set(size.Name, jsonx.Int(int64(size.Hours)))
		}
		return sizes
	case "SUPPORTED_LANGUAGES":
		return contracts.SupportedLanguages
	case "defaultUserPreferences":
		return contracts.DefaultUserPreferences().Object()
	case "MILLISECONDS_PER_DAY":
		return contracts.MillisecondsPerDay
	case "RETENTION_MAX_SECONDS":
		return contracts.RetentionMaxSeconds
	case "SECONDS_PER_DAY":
		return contracts.SecondsPerDay
	case "REDACTED_HEADER_VALUE":
		return contracts.RedactedHeaderValue
	case "SENSITIVE_HEADERS":
		items := testvec.Normalize(contracts.SensitiveHeaders).(*jsonx.Array).Items()
		return &testvec.Set{Items: items}
	case "tokenUsageUnattributedUserId":
		return contracts.TokenUsageUnattributedUserID
	case "usageUpstreamDimensionPrefix":
		return contracts.UsageUpstreamDimensionPrefix
	case "usageWithoutUpstreamDimensionValue":
		return contracts.UsageWithoutUpstreamDimensionValue
	case "WEB_SEARCH_BACKEND_NAMES":
		return contracts.WebSearchBackendNames
	}
	c.Fatal("unknown constant")
	return nil
}

func TestVectors(t *testing.T) {
	t.Parallel()
	identify := func(key any) contracts.NamedAPIKey {
		id, _ := object(key).String("id")
		name, _ := object(key).String("name")
		return contracts.NamedAPIKey{ID: id, Name: name}
	}
	testvec.RunWith(t, testvec.Options{Parallel: true}, testvec.Handlers{
		"constants": func(c *testvec.Case) { c.Check(constant(c), nil) },

		"formatAliasRuleBadges": func(c *testvec.Case) {
			badges := jsonx.NewArray()
			for _, badge := range contracts.AliasRuleBadges(object(c.Arg(0))) {
				badges.Append(jsonx.NewObject(jsonx.M("field", badge.Field), jsonx.M("label", badge.Label), jsonx.M("value", badge.Value)))
			}
			c.Check(badges, nil)
		},
		"formatAliasRulesInline":  func(c *testvec.Case) { c.Check(contracts.FormatAliasRulesInline(object(c.Arg(0))), nil) },
		"composeAliasDisplayName": func(c *testvec.Case) { c.Check(contracts.ComposeAliasDisplayName(text(c, 0), object(c.Arg(1))), nil) },

		"apiKeyNameCollator": func(c *testvec.Case) { c.Check(collation.CompareNumeric(text(c, 0), text(c, 1)), nil) },
		"compareApiKeyNames": func(c *testvec.Case) { c.Check(contracts.CompareAPIKeyNames(text(c, 0), text(c, 1)), nil) },
		"compareApiKeysByName": func(c *testvec.Case) {
			c.Check(contracts.CompareAPIKeysByName(identify(c.Arg(0)), identify(c.Arg(1))), nil)
		},
		"sortApiKeysByName": func(c *testvec.Case) {
			c.Check(contracts.SortAPIKeysByName(testvec.Arg[*jsonx.Array](c, 0).Items(), identify), nil)
		},
		"sortApiKeyIdsByName": func(c *testvec.Case) {
			names := map[string]string{}
			for _, entry := range testvec.Arg[*testvec.Map](c, 1).Entries {
				names[entry[0].(string)] = entry[1].(string)
			}
			c.Check(contracts.SortAPIKeyIDsByName(texts(c.Arg(0)), names), nil)
		},

		"isOpenAIResponsesRetentionSeconds": func(c *testvec.Case) {
			c.Check(contracts.IsOpenAIResponsesRetentionSeconds(c.Arg(0)), nil)
		},
		"isValidCodexAutoApprovalPattern": func(c *testvec.Case) {
			c.Check(contracts.IsValidCodexAutoApprovalPattern(text(c, 0)), nil)
		},
		"matchCodexAutoApprovalModel": func(c *testvec.Case) {
			match, err := contracts.MatchCodexAutoApprovalModel(c.Context(), texts(c.Arg(0)), texts(c.Arg(1)))
			if match == nil {
				c.Check(nil, err)
				return
			}
			c.Check(jsonx.NewObject(jsonx.M("patternIndex", jsonx.Int(int64(match.PatternIndex))), jsonx.M("slug", match.Slug)), err)
		},
		"selectCodexAutoApprovalModel": func(c *testvec.Case) {
			slug, ok, err := contracts.SelectCodexAutoApprovalModel(c.Context(), texts(c.Arg(0)), texts(c.Arg(1)))
			if !ok {
				c.Check(nil, err)
				return
			}
			c.Check(slug, err)
		},
		"normalizeClientSettingsOverrides": func(c *testvec.Case) {
			c.Check(overrides(object(c.Arg(0))).Normalize().Object(), nil)
		},
		"serializeClientSettingsOverrides": func(c *testvec.Case) {
			serialized, ok := overrides(object(c.Arg(0))).Serialize()
			if !ok {
				c.Check(nil, nil)
				return
			}
			c.Check(serialized, nil)
		},
		"parseClientSettingsOverrides": func(c *testvec.Case) {
			parsed, err := contracts.ParseClientSettingsOverrides(c.JSArg(0))
			c.Check(parsed.Object(), err)
		},
		"parseStoredClientSettingsOverrides": func(c *testvec.Case) {
			parsed, err := contracts.ParseStoredClientSettingsOverrides(text(c, 0), text(c, 1))
			if err != nil && errors.Unwrap(err) == nil {
				c.Error("no cause")
			}
			c.Check(parsed.Object(), err)
		},
		"resolveClientSettings": func(c *testvec.Case) {
			layer := func(key string) *contracts.ClientSettingsOverrides {
				if raw, ok := object(c.Arg(0)).Object(key); ok {
					return new(overrides(raw))
				}
				return nil
			}
			c.Check(contracts.ResolveClientSettings(layer("global"), layer("user"), layer("key")).Object(), nil)
		},

		"dumpErrorSchema":             zodtest.SafeParse(contracts.DumpErrorSchema),
		"dumpUpstreamRefSchema":       zodtest.SafeParse(contracts.DumpUpstreamRefSchema),
		"dumpTargetApiSchema":         zodtest.SafeParse(contracts.DumpTargetAPISchema),
		"dumpMetadataSchema":          zodtest.SafeParse(contracts.DumpMetadataSchema),
		"persistedDumpMetadataSchema": zodtest.SafeParse(contracts.PersistedDumpMetadataSchema),
		"dumpHeadersSchema":           zodtest.SafeParse(contracts.DumpHeadersSchema),
		"dumpBodyDescriptorSchema":    zodtest.SafeParse(contracts.DumpBodyDescriptorSchema),
		"dumpStreamEventSchema":       zodtest.SafeParse(contracts.DumpStreamEventSchema),
		"dumpStreamEventsSchema":      zodtest.SafeParse(contracts.DumpStreamEventsSchema),
		"dumpCaptureSchema":           zodtest.SafeParse(contracts.DumpCaptureSchema),
		"dumpStoredCaptureSchema":     zodtest.SafeParse(contracts.DumpStoredCaptureSchema),
		"dumpBrokerFrameSchema":       zodtest.SafeParse(contracts.DumpBrokerFrameSchema),

		"isGatewayPath": func(c *testvec.Case) { c.Check(contracts.IsGatewayPath(text(c, 0)), nil) },
		"percentileFromBuckets": func(c *testvec.Case) {
			var buckets []contracts.HistogramBucket
			for _, raw := range testvec.Arg[*jsonx.Array](c, 0).All() {
				o := object(raw)
				buckets = append(buckets, contracts.HistogramBucket{
					Lower: *float(o.Field("lower")), Upper: float(o.Field("upper")), Count: *float(o.Field("count")),
				})
			}
			c.Check(contracts.PercentileFromBuckets(buckets, number(c, 1)))
		},

		"isMetricsHourlyBucket":      func(c *testvec.Case) { c.Check(contracts.IsMetricsHourlyBucket(text(c, 0)), nil) },
		"isMetricsBucketGranularity": func(c *testvec.Case) { c.Check(contracts.IsMetricsBucketGranularity(c.Arg(0)), nil) },
		"metricsBucketHours":         func(c *testvec.Case) { c.Check(contracts.MetricsBucketHours(text(c, 0)), nil) },
		"metricsBucketStart": func(c *testvec.Case) {
			c.Check(contracts.MetricsBucketStart(number(c, 0), number(c, 1), number(c, 2)), nil)
		},
		"metricsDayOrdinal": func(c *testvec.Case) { c.Check(contracts.MetricsDayOrdinal(text(c, 0)), nil) },
		"parseMetricsHour":  func(c *testvec.Case) { c.Check(contracts.ParseMetricsHour(text(c, 0))) },
		"metricsHourKey":    func(c *testvec.Case) { c.Check(contracts.MetricsHourKey(number(c, 0))) },
		"createMetricsBucket": func(c *testvec.Case) {
			options := object(c.Arg(0))
			bucket, _ := options.String("bucket")
			stage := "create"
			key, err := contracts.NewMetricsBucket(contracts.MetricsBucketOptions{
				Bucket: bucket, TimeZone: pointer[string](options.Field("timeZone")), Start: pointer[string](options.Field("start")),
				TimezoneOffsetMinutes: *float(options.Field("timezoneOffsetMinutes")),
			})
			result := ""
			if err == nil {
				stage = "map"
				result, err = key(text(c, 1))
			}
			c.Check(result, err)
			if err != nil {
				c.Diff("stage", c.Raw.Field("stage"), stage)
			}
		},

		"parsePerformanceOperation": func(c *testvec.Case) { c.Check(contracts.ParsePerformanceOperation(c.Arg(0))) },
		"currentHour": func(c *testvec.Case) {
			now, err := time.Parse(time.RFC3339Nano, testvec.Field[string](c, "now"))
			if err != nil {
				c.Fatal(err)
			}
			c.Check(contracts.HourOf(now), nil)
		},

		"parseUserPreferences": func(c *testvec.Case) {
			preferences, err := contracts.ParseUserPreferences(c.Arg(0))
			c.Check(preferences.Object(), err)
		},
		"serializeUserPreferences": func(c *testvec.Case) {
			o := object(c.Arg(0))
			quota, _ := o.String("quotaDisplay")
			preferences := contracts.UserPreferences{QuotaDisplay: shared.QuotaDisplay(quota), Language: pointer[string](o.Field("language"))}
			preferences.UITextEditor, _ = o.Bool("uiTextEditor")
			preferences.MergeModelVariants, _ = o.Bool("mergeModelVariants")
			preferences.FoldSmallSeries, _ = o.Bool("foldSmallSeries")
			c.Check(preferences.Serialize(), nil)
		},
		"parseStoredUserPreferences": func(c *testvec.Case) {
			preferences, err := contracts.ParseStoredUserPreferences(text(c, 0), text(c, 1))
			c.Check(preferences.Object(), err)
		},

		"isSensitiveHeader":      func(c *testvec.Case) { c.Check(contracts.IsSensitiveHeader(text(c, 0)), nil) },
		"isWebSearchBackendName": func(c *testvec.Case) { c.Check(contracts.IsWebSearchBackendName(c.Arg(0)), nil) },
		"assertWebSearchBackendName": func(c *testvec.Case) {
			c.Check(contracts.AssertWebSearchBackendName(c.Arg(0)))
		},

		"usageUpstreamDimensionValue": func(c *testvec.Case) {
			c.Check(contracts.UsageUpstreamDimensionValue(pointer[string](c.Arg(0))), nil)
		},
		"usageUpstreamFromDimensionValue": func(c *testvec.Case) {
			c.Check(contracts.UsageUpstreamFromDimensionValue(text(c, 0)))
		},
		"usageMetricRows": func(c *testvec.Case) {
			rows, err := usageRecord(object(c.Arg(0))).MetricRows()
			c.Check(fromRows(rows), err)
		},
		"usageMetrics": func(c *testvec.Case) {
			c.Check(fromRows(contracts.NewUsageMetrics(object(c.Arg(0)), object(c.Arg(1)))), nil)
		},
		"tokenUsageQuantities": func(c *testvec.Case) {
			o := object(c.Arg(0))
			c.Check(contracts.TokenUsage{
				Input: float(o.Field("input")), InputCacheRead: float(o.Field("input_cache_read")),
				InputCacheWrite: float(o.Field("input_cache_write")), InputCacheWrite1h: float(o.Field("input_cache_write_1h")),
				InputImage: float(o.Field("input_image")), Output: float(o.Field("output")),
				OutputImage: float(o.Field("output_image")), Tier: pointer[string](o.Field("tier")),
			}.Quantities())
		},
		"sumInputTokenQuantities": func(c *testvec.Case) { c.Check(contracts.SumInputTokenQuantities(object(c.Arg(0)))) },
		"outputTokenQuantity":     func(c *testvec.Case) { c.Check(contracts.OutputTokenQuantity(object(c.Arg(0)))) },
		"mergeUsageQuantities": func(c *testvec.Case) {
			var entries []contracts.UsageQuantities
			for _, entry := range testvec.Arg[*jsonx.Array](c, 0).All() {
				entries = append(entries, object(entry))
			}
			c.Check(contracts.MergeUsageQuantities(entries...))
		},
	})
}

func TestUsageMetricsRetainNullUntilValidation(t *testing.T) {
	metrics := contracts.NewUsageMetrics(jsonx.NewObject(jsonx.M("output_tokens", nil)), nil)
	if len(metrics) != 1 || metrics[0].Metric != "output_tokens" || metrics[0].Quantity != nil {
		t.Fatalf("got %+v", metrics)
	}
	record := contracts.UsageRecord{Metrics: metrics}
	if _, err := record.MetricRows(); err == nil || err.Error() != "usage metric output_tokens quantity must be a decimal string: null" {
		t.Fatalf("got %v", err)
	}
}
