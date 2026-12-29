package shared

import (
	"context"
	"fmt"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
)

var tokenUsageKeys = [...]string{"input", "input_cache_read", "input_cache_write", "input_cache_write_1h", "input_image", "output", "output_image"}

func TokenUsage(counts *jsonx.Object) *jsonx.Object {
	out := jsonx.NewObject()
	for _, key := range tokenUsageKeys {
		if n, ok := counts.Number(key); ok && n.Float64() > 0 {
			out.Set(key, n)
		}
	}
	if tier := counts.Field("tier"); tier != nil {
		out.Set("tier", tier)
	}
	return out
}

func TokenUsageFromBillableUsage(billable *jsonx.Object) *jsonx.Object {
	if billable == nil {
		return nil
	}
	counts := jsonx.NewObject()
	for i, key := range [...]string{"input", "cacheRead", "cacheWrite", "cacheWrite1h", "inputImage", "output", "outputImage"} {
		counts.Set(tokenUsageKeys[i], billable.Field(key))
	}
	counts.Set("tier", billable.Field("tier"))
	return TokenUsage(counts)
}

func firstNumber(values ...jsonx.Value) float64 {
	for _, value := range values {
		if n, ok := jsonx.ReadFinite(value); ok {
			return n
		}
	}
	return 0
}

func OpenAICacheTokensFromUsage(value jsonx.Value) (read, write float64) {
	usage, _ := value.(*jsonx.Object)
	details, _ := usage.Object("prompt_tokens_details")
	return firstNumber(details.Field("cached_tokens"), usage.Field("prompt_cache_hit_tokens"), usage.Field("cached_tokens")),
		firstNumber(details.Field("cache_creation_input_tokens"), details.Field("cache_write_tokens"))
}

type TokenTotals struct {
	InputTokens, OutputTokens, CacheRead, CacheWrite float64
	TotalTokens                                      *float64
}

// CachedTokenConventionFromTotals returns "" for ambiguous totals.
func CachedTokenConventionFromTotals(c TokenTotals) string {
	cached := c.CacheRead + c.CacheWrite
	if c.TotalTokens == nil || cached == 0 {
		return ""
	}
	inclusive := c.InputTokens+c.OutputTokens == *c.TotalTokens
	exclusive := c.InputTokens+cached+c.OutputTokens == *c.TotalTokens
	if inclusive == exclusive {
		return ""
	}
	if inclusive {
		return "inclusive"
	}
	return "exclusive"
}

func FoldsExclusiveCacheTokens(declaredExclusive bool, c TokenTotals, identity string) (bool, error) {
	verdict := CachedTokenConventionFromTotals(c)
	cached := c.CacheRead + c.CacheWrite
	figures := func() string {
		total := "absent"
		if c.TotalTokens != nil {
			total = jsonx.FormatFloat(*c.TotalTokens)
		}
		return fmt.Sprintf("%s: input=%s cached=%s output=%s total=%s", identity, jsonx.FormatFloat(c.InputTokens), jsonx.FormatFloat(cached), jsonx.FormatFloat(c.OutputTokens), total)
	}
	if declaredExclusive && verdict == "inclusive" {
		return false, jsonx.RangeErrorf("usageCachedTokensAccounting is set to exclusive, but total_tokens says this upstream already counts the cache buckets inside the input total; folding would over-charge input by %s tokens — set usageCachedTokensAccounting to auto for %s", jsonx.FormatFloat(cached), figures())
	}
	if declaredExclusive || verdict == "exclusive" {
		return true, nil
	}
	if cached > c.InputTokens {
		return false, jsonx.RangeErrorf("cache counts exceed the input total and total_tokens does not say the cache buckets are reported outside it; if they are, set usageCachedTokensAccounting to exclusive for %s", figures())
	}
	return false, nil
}

type UsageMeasurement struct {
	Quantities  contracts.UsageQuantities
	ServiceTier jsonx.Value // string, null or undefined
}

func RequestOnlyUsageMeasurement() UsageMeasurement {
	return UsageMeasurement{Quantities: jsonx.NewObject(), ServiceTier: jsonx.Undefined}
}

func TokenUsageMeasurement(usage *jsonx.Object) (UsageMeasurement, error) {
	count := func(key string) *float64 {
		n, ok := usage.Number(key)
		if !ok {
			return nil
		}
		return new(n.Float64())
	}
	tokens := contracts.TokenUsage{
		Input: count("input"), InputCacheRead: count("input_cache_read"), InputCacheWrite: count("input_cache_write"),
		InputCacheWrite1h: count("input_cache_write_1h"), InputImage: count("input_image"), Output: count("output"), OutputImage: count("output_image"),
	}
	quantities, err := tokens.Quantities()
	return UsageMeasurement{Quantities: quantities, ServiceTier: usage.Field("tier")}, err
}

func pricingContextFromUsage(m UsageMeasurement) (pricing.Context, error) {
	input, err := contracts.SumInputTokenQuantities(m.Quantities)
	c := pricing.Context{InputTokens: input}
	if tier, ok := m.ServiceTier.(string); ok {
		c.ServiceTier = &tier
	}
	return c, err
}

func RecordUsage(ctx context.Context, keyID string, identity contracts.MeteredModelIdentity, m UsageMeasurement, db *repo.Repo) error {
	if db == nil {
		var err error
		if db, err = repo.Get(); err != nil {
			return err
		}
	}
	pc, err := pricingContextFromUsage(m)
	if err != nil {
		return err
	}
	priced, err := pricing.PriceRequest(identity.Pricing, pc)
	if err != nil {
		return err
	}
	record := contracts.UsageRecord{
		KeyID: keyID, Model: identity.Model, Upstream: &identity.Upstream, Hour: contracts.HourOf(time.Now()),
		PricingSelector: priced.Selector, Requests: 1, Metrics: contracts.NewUsageMetrics(m.Quantities, priced.Rates),
	}
	usedAt := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	return RunBoth(
		func() error { return db.Usage.Record(ctx, record) },
		func() error { return db.APIKeys.SetLastUsedAt(ctx, keyID, usedAt) },
	)
}
