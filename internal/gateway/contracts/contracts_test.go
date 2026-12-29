package contracts_test

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestMatchCodexAutoApprovalModelCanceled(t *testing.T) {
	t.Parallel()
	cause := errors.New("client is gone")
	ctx, cancel := context.WithTimeoutCause(t.Context(), 50*time.Millisecond, cause)
	defer cancel()
	slug := strings.Repeat("a", 60) + "!"
	if _, err := contracts.MatchCodexAutoApprovalModel(ctx, []string{slug}, []string{`(a|aa)+\1?(?=$)`}); !errors.Is(err, cause) {
		t.Errorf("got error %v", err)
	}
}

// Storage may hold numbers in a form that JSON.parse does not keep.
func TestParseStoredClientSettingsNumbers(t *testing.T) {
	t.Parallel()
	settings, err := contracts.ParseStoredClientSettingsOverrides(`{"openaiResponsesRetentionSeconds":8.6400e4}`, "global")
	if err != nil {
		t.Fatal(err)
	}
	if text, _ := settings.Serialize(); text != `{"openaiResponsesRetentionSeconds":86400}` {
		t.Errorf("got %s", text)
	}
}

func TestParseStoredKeepsCause(t *testing.T) {
	t.Parallel()
	_, err := contracts.ParseStoredUserPreferences("{", "user 7")
	var syntax *jsonx.SyntaxError
	if !errors.As(errors.Unwrap(err), &syntax) {
		t.Errorf("got cause %v", errors.Unwrap(err))
	}
	var class *jsonx.TypeError
	if !errors.As(err, &class) {
		t.Errorf("%T is not a TypeError", err)
	}
}

func checkTypeError(t *testing.T, err error, message string) {
	t.Helper()
	var typeErr *jsonx.TypeError
	if !errors.As(err, &typeErr) || err.Error() != message {
		t.Errorf("got %T %v, want TypeError %q", err, err, message)
	}
}

func TestAliasRuleBadgesReasoningAdaptive(t *testing.T) {
	t.Parallel()
	for _, value := range []jsonx.Value{nil, jsonx.Int(0), "yes"} {
		rules := jsonx.NewObject(jsonx.M("reasoning", jsonx.NewObject(
			jsonx.M("effort", "high"), jsonx.M("adaptive", value))))
		badges := contracts.AliasRuleBadges(rules)
		if len(badges) != 1 || badges[0].Field != "reasoning.effort" || badges[0].Label != "high effort" {
			t.Errorf("adaptive %v: badges %+v", value, badges)
		}
		if got := contracts.FormatAliasRulesInline(rules); got != "high effort" {
			t.Errorf("adaptive %v: inline %q", value, got)
		}
	}
	for _, test := range []struct {
		value bool
		label string
	}{{true, "adaptive"}, {false, "non-adaptive"}} {
		rules := jsonx.NewObject(jsonx.M("reasoning", jsonx.NewObject(jsonx.M("adaptive", test.value))))
		badges := contracts.AliasRuleBadges(rules)
		if len(badges) != 1 || badges[0].Label != test.label {
			t.Errorf("adaptive %v: badges %+v", test.value, badges)
		}
	}
}

func TestAliasRuleBadgesRawNumberThrows(t *testing.T) {
	t.Parallel()
	raw, err := jsonx.RawNumber("1")
	if err != nil {
		t.Fatal(err)
	}
	rules := jsonx.NewObject(jsonx.M("reasoning", jsonx.NewObject(jsonx.M("effort", raw))))
	defer func() {
		caught, ok := recover().(*jsonx.TypeError)
		if !ok || caught.Error() != "Cannot convert object to primitive value" {
			t.Errorf("panic %v", caught)
		}
	}()
	contracts.AliasRuleBadges(rules)
}

func TestAssertWebSearchBackendNameRawNumber(t *testing.T) {
	t.Parallel()
	raw, err := jsonx.RawNumber("1")
	if err != nil {
		t.Fatal(err)
	}
	_, err = contracts.AssertWebSearchBackendName(raw)
	checkTypeError(t, err, "Cannot convert object to primitive value")
	_, err = contracts.AssertWebSearchBackendName("bogus")
	checkTypeError(t, err, "Invalid web search backend: bogus")
	if name, err := contracts.AssertWebSearchBackendName("tavily"); err != nil || name != contracts.Tavily {
		t.Errorf("got %q, %v", name, err)
	}
}

func TestCreateMetricsBucketShortYearHourly(t *testing.T) {
	t.Parallel()
	utc := "UTC"
	for _, test := range []struct {
		bucket string
		hour   string
		want   string
	}{
		{"2h", "0500-06-01T12", "500-06-01T102"},
		{"4h", "0999-01-01T03", "999-01-01T000"},
	} {
		key, err := contracts.NewMetricsBucket(contracts.MetricsBucketOptions{Bucket: test.bucket, TimeZone: &utc})
		if err != nil {
			t.Fatal(err)
		}
		got, err := key(test.hour)
		if err != nil || got != test.want {
			t.Errorf("%s %s: got %q, %v, want %q", test.bucket, test.hour, got, err, test.want)
		}
	}
}

func TestAliasRuleBadgesUint8Array(t *testing.T) {
	t.Parallel()
	rules := jsonx.NewObject(jsonx.M("reasoning", jsonx.NewObject(jsonx.M("effort", []byte("5")))))
	badges := contracts.AliasRuleBadges(rules)
	if len(badges) != 1 || badges[0].Label != "53 effort" {
		t.Errorf("badges %+v", badges)
	}
}

func TestAssertWebSearchBackendNameUint8Array(t *testing.T) {
	t.Parallel()
	_, err := contracts.AssertWebSearchBackendName([]byte("1"))
	checkTypeError(t, err, "Invalid web search backend: 49")
}

func TestCreateMetricsBucketFiveDigitYearHourly(t *testing.T) {
	t.Parallel()
	tokyo := "Asia/Tokyo"
	key, err := contracts.NewMetricsBucket(contracts.MetricsBucketOptions{Bucket: "2h", TimeZone: &tokyo})
	if err != nil {
		t.Fatal(err)
	}
	got, err := key("9999-12-31T23")
	if err != nil || got != "10000-01-01NaN" {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestMetricsBucketHoursDaySuffix(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		bucket string
		want   float64
	}{
		{"0d", 0}, {"01d", 24}, {"-1d", -24}, {" 1d", 24},
		{"1e1d", 240}, {"Infinityd", math.Inf(1)}, {"1.5d", 36},
		{"x", 0}, {"1e1x", 240}, {"Infinityx", math.Inf(1)}, {"0x10x", 384}, {" ", 0},
	} {
		got := contracts.MetricsBucketHours(test.bucket)
		if got != test.want {
			t.Errorf("%q: got %v, want %v", test.bucket, got, test.want)
		}
	}
	for _, bucket := range []string{"0d", "01d", "-1d", " 1d", "1e1d", "Infinityd", "1.5d", "x", "1e1x", "Infinityx", "0x10x", " "} {
		if contracts.IsMetricsBucketGranularity(bucket) {
			t.Errorf("IsMetricsBucketGranularity(%q) = true", bucket)
		}
	}
}

func TestIsOpenAIResponsesRetentionSecondsRawNumber(t *testing.T) {
	t.Parallel()
	for _, token := range []string{"86400", "8.64e4", "86400.0", "0", "-0"} {
		raw, err := jsonx.RawNumber(token)
		if err != nil {
			t.Fatal(err)
		}
		if contracts.IsOpenAIResponsesRetentionSeconds(raw) {
			t.Errorf("raw %s accepted", token)
		}
	}
	for _, value := range []jsonx.Value{jsonx.Float(86400), jsonx.Int(0), jsonx.Float(315360000)} {
		if !contracts.IsOpenAIResponsesRetentionSeconds(value) {
			t.Errorf("%v rejected", value)
		}
	}
	if contracts.IsOpenAIResponsesRetentionSeconds("86400") {
		t.Error("string accepted")
	}
}

func TestParseUserPreferencesExplicitUndefined(t *testing.T) {
	t.Parallel()
	object := jsonx.NewObject()
	for _, key := range []string{"quotaDisplay", "language", "uiTextEditor", "mergeModelVariants", "foldSmallSeries"} {
		object.Define(key, jsonx.Undefined)
	}
	got, err := contracts.ParseUserPreferences(object)
	if err != nil || got != contracts.DefaultUserPreferences() {
		t.Errorf("got %+v, %v", got, err)
	}
	object = jsonx.NewObject()
	object.Define("quotaDisplay", jsonx.Undefined)
	object.Define("language", "en")
	object.Define("uiTextEditor", jsonx.Undefined)
	got, err = contracts.ParseUserPreferences(object)
	if err != nil || got.Language == nil || *got.Language != "en" {
		t.Errorf("got %+v, %v", got, err)
	}
	_, err = contracts.ParseUserPreferences(jsonx.NewObject(jsonx.M("quotaDisplay", nil)))
	checkTypeError(t, err, "preferences.quotaDisplay is not one of remaining, used")
	_, err = contracts.ParseUserPreferences(jsonx.NewObject(jsonx.M("uiTextEditor", nil)))
	checkTypeError(t, err, "preferences.uiTextEditor must be a boolean")
}

func TestPercentileFromBucketsNaNCount(t *testing.T) {
	t.Parallel()
	upper := 1.0
	got, err := contracts.PercentileFromBuckets([]contracts.HistogramBucket{
		{Lower: 0, Upper: &upper, Count: math.NaN()},
	}, 0.5)
	if got != nil || err == nil || err.Error() != "Performance percentile rank exceeds the histogram count" {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestDefaultOffloadLargeRequestFields(t *testing.T) {
	for kind, want := range map[string]bool{"cloudflare": true, "node": false, "Cloudflare": false} {
		if got := contracts.DefaultOffloadLargeRequestFields(kind); got != want {
			t.Errorf("runtime %q: got %t, want %t", kind, got, want)
		}
	}
}
