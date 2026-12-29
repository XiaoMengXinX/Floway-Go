package pricing_test

import (
	"errors"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func object(v any) *jsonx.Object {
	o, _ := v.(*jsonx.Object)
	return o
}

func toEntry(v any) pricing.Entry {
	entry := v.(*jsonx.Object)
	return pricing.Entry{Selector: object(entry.Field("selector")), Rates: object(entry.Field("rates"))}
}

func toPricing(v any) *pricing.ModelPricing {
	result := &pricing.ModelPricing{}
	entries, _ := v.(*jsonx.Object).Array("entries")
	for _, entry := range entries.All() {
		result.Entries = append(result.Entries, toEntry(entry))
	}
	return result
}

// visible copies value like JSON.stringify: members whose value is undefined
// are omitted.
func visible(v any) any {
	switch v := v.(type) {
	case *jsonx.Object:
		if v == nil {
			return nil
		}
		out := jsonx.NewObject()
		for key, value := range v.All() {
			if value != jsonx.Undefined {
				out.Set(key, visible(value))
			}
		}
		return out
	case *jsonx.Array:
		if v == nil {
			return nil
		}
		out := jsonx.NewArray()
		for _, item := range v.All() {
			out.Append(visible(item))
		}
		return out
	}
	return v
}

func fromEntry(entry pricing.Entry) *jsonx.Object {
	result := jsonx.NewObject()
	if entry.Selector != nil {
		result.Set("selector", entry.Selector)
	}
	result.Set("rates", visible(entry.Rates))
	return result
}

func fromPricing(p *pricing.ModelPricing) any {
	if p == nil {
		return nil
	}
	entries := jsonx.NewArray()
	for _, entry := range p.Entries {
		entries.Append(fromEntry(entry))
	}
	return jsonx.NewObject(jsonx.M("entries", entries))
}

func fromIssue(issue pricing.Issue) any {
	result := jsonx.NewObject(jsonx.M("code", string(issue.Code)))
	setIndex := func() { result.Set("entryIndex", jsonx.Int(int64(issue.EntryIndex))) }
	setIndexes := func() { result.Set("entryIndexes", testvec.Normalize(issue.EntryIndexes)) }
	switch issue.Code {
	case pricing.EmptyRates, pricing.InvalidSelector:
		setIndex()
	case pricing.InvalidRate:
		setIndex()
		result.Set("metric", issue.Metric)
	case pricing.BaseCount:
		setIndexes()
	case pricing.RateMetrics:
		setIndex()
		result.Set("baseIndex", jsonx.Int(int64(issue.BaseIndex)))
		result.Set("missingMetrics", testvec.Normalize(issue.MissingMetrics))
		result.Set("addedMetrics", testvec.Normalize(issue.AddedMetrics))
	case pricing.DuplicateSelector:
		result.Set("selector", issue.Selector)
		result.Set("selectorKey", issue.SelectorKey)
		setIndexes()
	case pricing.ThresholdOperatorConflict:
		result.Set("axisId", issue.AxisID)
		result.Set("value", jsonx.Int(issue.Value))
		setIndexes()
	}
	result.Set("error", jsonx.NewObject(jsonx.M("name", testvec.ErrorName(issue.Err)), jsonx.M("message", issue.Err.Error())))
	return result
}

// undefinedCoordinate reports whether a selector vector relies on a member that
// exists with the value undefined. In Go that is a missing member, and hence a
// base selector.
func undefinedCoordinate(c *testvec.Case) bool {
	name, _ := c.Raw.String("name")
	return slices.Contains([]string{"tier undefined", "threshold undefined"}, name)
}

func TestVectors(t *testing.T) {
	t.Parallel()
	binary := func(operation func(jsonx.Value, jsonx.Value) (string, error)) func(*testvec.Case) {
		return func(c *testvec.Case) { c.Check(operation(c.Arg(0), c.Arg(1))) }
	}
	label := func(c *testvec.Case, i int, fallback string) string {
		if text, ok := c.Arg(i).(string); ok {
			return text
		}
		return fallback
	}
	testvec.RunWith(t, testvec.Options{Parallel: true}, testvec.Handlers{
		"parseDecimalString": func(c *testvec.Case) {
			c.Check(pricing.ParseDecimalString(c.Arg(0), label(c, 1, "decimal")))
		},
		"parseNonNegativeDecimalString": func(c *testvec.Case) {
			c.Check(pricing.ParseNonNegativeDecimalString(c.Arg(0), label(c, 1, "decimal")))
		},
		"addDecimalStrings":      binary(pricing.AddDecimalStrings),
		"multiplyDecimalStrings": binary(pricing.MultiplyDecimalStrings),
		"divideDecimalString":    binary(pricing.DivideDecimalString),
		"decimalStringIsZero": func(c *testvec.Case) {
			c.Check(pricing.DecimalStringIsZero(c.Arg(0)))
		},
		"decimalStringToNumber": func(c *testvec.Case) {
			c.Check(pricing.DecimalStringToFloat(c.Arg(0)))
		},

		"BILLING_METRICS": func(c *testvec.Case) { c.Check(pricing.BillingMetrics, nil) },
		"PRICING_AXES": func(c *testvec.Case) {
			axes := jsonx.NewArray()
			for _, axis := range pricing.Axes {
				axes.Append(jsonx.NewObject(jsonx.M("id", axis.ID), jsonx.M("kind", string(axis.Kind)),
					jsonx.M("label", axis.Label), jsonx.M("contextKey", axis.ContextKey)))
			}
			c.Check(axes, nil)
		},
		"billableServiceTier": func(c *testvec.Case) {
			tier, _ := c.Arg(0).(string)
			if billable, ok := pricing.BillableServiceTier(tier); ok {
				c.Check(billable, nil)
			} else {
				c.Check(nil, nil)
			}
		},
		"parseBillingMetric": func(c *testvec.Case) {
			c.Check(pricing.ParseBillingMetric(c.Arg(0), label(c, 1, "billing metric")))
		},
		"canonicalizePricingSelector": func(c *testvec.Case) {
			got, err := pricing.CanonicalSelector(object(c.Arg(0)))
			if undefinedCoordinate(c) {
				if err != nil || got.Len() != 0 {
					c.Errorf("got %v, %v", got.Keys(), err)
				}
				return
			}
			c.Check(got, err)
			if err == nil && !slices.IsSortedFunc(got.Keys(), jsonx.Compare) {
				c.Errorf("keys not in canonical order: %q", got.Keys())
			}
		},
		"canonicalPricingSelectorKey": func(c *testvec.Case) {
			got, err := pricing.CanonicalSelectorKey(object(c.Arg(0)))
			if undefinedCoordinate(c) {
				if err != nil || got != "{}" {
					c.Errorf("got %s, %v", got, err)
				}
				return
			}
			c.Check(got, err)
		},
		"parsePricingSelectorKey": func(c *testvec.Case) {
			c.Check(pricing.ParseSelectorKey(testvec.Arg[string](c, 0)))
		},
		"collectModelPricingIssues": func(c *testvec.Case) {
			issues := jsonx.NewArray()
			for _, issue := range toPricing(c.JSArg(0)).Issues() {
				issues.Append(fromIssue(issue))
			}
			c.Check(issues, nil)
		},
		"validateModelPricing": func(c *testvec.Case) {
			c.Check(jsonx.Undefined, toPricing(c.JSArg(0)).Validate())
		},
		"modelPricing": func(c *testvec.Case) {
			var entries []pricing.Entry
			args, _ := c.Raw.Array("args")
			for i := range args.Len() {
				entries = append(entries, toEntry(c.JSArg(i)))
			}
			got, err := pricing.New(entries...)
			c.Check(fromPricing(got), err)
		},
		"perMillionTokenRates": func(c *testvec.Case) {
			input := object(c.JSArg(0))
			got, err := pricing.PerMillionTokenRates(c.JSArg(0))
			c.Check(got, err)
			if err == nil && input != nil && !slices.Equal(got.Keys(), input.Keys()) {
				c.Errorf("keys %q, want %q", got.Keys(), input.Keys())
			}
		},
		"tokenPricingEntry": func(c *testvec.Case) {
			got, err := pricing.TokenEntry(c.JSArg(0), object(c.Arg(1)))
			c.Check(fromEntry(got), err)
		},
		"tokenBasePricing": func(c *testvec.Case) {
			got, err := pricing.TokenBase(c.JSArg(0))
			c.Check(fromPricing(got), err)
		},
		"priceRequest": func(c *testvec.Case) {
			var list *pricing.ModelPricing
			if arg := c.JSArg(0); arg != nil {
				list = toPricing(arg)
			}
			var context pricing.Context
			if tier, ok := object(c.Arg(1)).String("serviceTier"); ok {
				context.ServiceTier = &tier
			}
			if tokens, ok := object(c.Arg(1)).Number("inputTokens"); ok {
				context.InputTokens = new(tokens.Float64())
			}
			got, err := pricing.PriceRequest(list, context)
			c.Check(jsonx.NewObject(jsonx.M("selector", got.Selector), jsonx.M("rates", visible(got.Rates))), err)
		},
	})
}

func TestPriceRequestConcurrently(t *testing.T) {
	t.Parallel()
	list := toPricing(jsonx.NewObject(jsonx.M("entries", jsonx.NewArray(
		jsonx.NewObject(jsonx.M("rates", jsonx.NewObject(jsonx.M("input_tokens", "1"))))))))
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			got, err := pricing.PriceRequest(list, pricing.Context{InputTokens: new(5.0)})
			if err != nil || got.Rates != list.Entries[0].Rates {
				t.Errorf("got %v, %v", got, err)
			}
		})
	}
	group.Wait()
}

func TestParseSelectorKeyReportsJSONErrors(t *testing.T) {
	t.Parallel()
	var syntax *jsonx.SyntaxError
	if _, err := pricing.ParseSelectorKey("{"); !errors.As(err, &syntax) || !strings.HasPrefix(err.Error(), "Expected property name") {
		t.Errorf("got %v", err)
	}
}

func requireTypeError(t *testing.T, err error, message string) {
	t.Helper()
	var typeErr *jsonx.TypeError
	if !errors.As(err, &typeErr) || err.Error() != message {
		t.Errorf("got %T %v, want TypeError %q", err, err, message)
	}
}

func TestPerMillionTokenRatesValueConversion(t *testing.T) {
	t.Parallel()
	got, err := pricing.PerMillionTokenRates(jsonx.NewObject(jsonx.M("input_tokens", jsonx.Float(5))))
	if err != nil || got.Field("input_tokens") != "0.000005" {
		t.Errorf("number: got %v, %v", got, err)
	}
	got, err = pricing.PerMillionTokenRates(jsonx.NewObject(jsonx.M("input_tokens", jsonx.NewArray(jsonx.Float(1)))))
	if err != nil || got.Field("input_tokens") != "0.000001" {
		t.Errorf("array value: got %v, %v", got, err)
	}

	raw, err := jsonx.RawNumber("1")
	if err != nil {
		t.Fatal(err)
	}
	undefined := jsonx.NewObject()
	undefined.Define("input_tokens", jsonx.Undefined)
	for _, test := range []struct {
		name  string
		value jsonx.Value
		want  string
	}{
		{"true", true, "decimal dividend must be a decimal string: true"},
		{"null", nil, "Cannot read properties of null (reading 'length')"},
		{"object", jsonx.NewObject(), "decimal dividend must be a decimal string: {}"},
		{"array", jsonx.NewArray(), "decimal dividend must be a decimal string of at most 2048 characters: []"},
		{"array undefined", jsonx.NewArray(jsonx.Undefined), "decimal dividend must be a decimal string: [null]"},
		{"undefined", jsonx.Undefined, "Cannot read properties of undefined (reading 'length')"},
		{"raw number", raw, "Cannot convert object to primitive value"},
		{"NaN", jsonx.Float(math.NaN()), "decimal dividend must be a decimal string: null"},
	} {
		var input *jsonx.Object
		if test.name == "undefined" {
			input = undefined
		} else {
			input = jsonx.NewObject(jsonx.M("input_tokens", test.value))
		}
		_, err := pricing.PerMillionTokenRates(input)
		requireTypeError(t, err, test.want)
	}

	for _, published := range []jsonx.Value{nil, jsonx.Undefined, (*jsonx.Object)(nil)} {
		_, err := pricing.PerMillionTokenRates(published)
		requireTypeError(t, err, "Cannot convert undefined or null to object")
	}
	if got, err := pricing.PerMillionTokenRates(jsonx.Float(5)); err != nil || got.Len() != 0 {
		t.Errorf("number published: got %v, %v", got, err)
	}
	if got, err := pricing.PerMillionTokenRates(jsonx.NewArray("5")); err != nil || got.Field("0") != "0.000005" {
		t.Errorf("array published: got %v, %v", got, err)
	}
	if got, err := pricing.PerMillionTokenRates("15"); err != nil || got.Field("0") != "0.000001" || got.Field("1") != "0.000005" {
		t.Errorf("string published: got %v, %v", got, err)
	}
	rawPublished, err := jsonx.RawNumber("1")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := pricing.PerMillionTokenRates(rawPublished); err != nil || got.Field("rawJSON") != "0.000001" {
		t.Errorf("raw published: got %v, %v", got, err)
	}
	if _, err := pricing.TokenEntry(jsonx.Float(5), nil); err == nil || err.Error() != "price vector must contain at least one rate" {
		t.Errorf("TokenEntry number: %v", err)
	}
}

func TestDecimalStringsConvertValuesLikeJavaScript(t *testing.T) {
	t.Parallel()
	raw, err := jsonx.RawNumber("1")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := pricing.ParseDecimalString(jsonx.Float(5), "decimal"); err != nil || got != "5" {
		t.Errorf("number: got %q, %v", got, err)
	}
	if got, err := pricing.AddDecimalStrings(jsonx.Float(5), "1"); err != nil || got != "6" {
		t.Errorf("add number: got %q, %v", got, err)
	}
	if got, err := pricing.MultiplyDecimalStrings(jsonx.Float(2.5), "2"); err != nil || got != "5" {
		t.Errorf("multiply number: got %q, %v", got, err)
	}
	if got, err := pricing.DivideDecimalString(jsonx.Float(5), "2"); err != nil || got != "2.5" {
		t.Errorf("divide number: got %q, %v", got, err)
	}
	_, err = pricing.DecimalStringIsZero(jsonx.Float(0))
	requireTypeError(t, err, "value.startsWith is not a function")
	if got, err := pricing.DecimalStringToFloat(jsonx.Float(1.5)); err != nil || got != 1.5 {
		t.Errorf("to float: got %v, %v", got, err)
	}
	for _, test := range []struct {
		value jsonx.Value
		want  string
	}{
		{nil, "Cannot read properties of null (reading 'length')"},
		{jsonx.Undefined, "Cannot read properties of undefined (reading 'length')"},
		{jsonx.NewObject(), "decimal must be a decimal string: {}"},
		{jsonx.NewArray(), "decimal must be a decimal string of at most 512 characters: []"},
		{raw, "Cannot convert object to primitive value"},
	} {
		_, err := pricing.ParseDecimalString(test.value, "decimal")
		requireTypeError(t, err, test.want)
	}
	_, err = pricing.ParseNonNegativeDecimalString(jsonx.Float(5), "price")
	requireTypeError(t, err, "price must be a decimal string: 5")
}

func TestDecimalUint8ArrayValues(t *testing.T) {
	t.Parallel()
	got, err := pricing.DivideDecimalString([]byte("5"), "1000000")
	if err != nil || got != "0.000053" {
		t.Errorf("divide bytes: got %q, %v", got, err)
	}
	rates, err := pricing.PerMillionTokenRates([]byte("5"))
	if err != nil || rates.Len() != 1 || rates.Field("0") != "0.000053" {
		t.Errorf("per million bytes: got %v, %v", rates, err)
	}
}

func TestDecimalZeroNumberThrows(t *testing.T) {
	t.Parallel()
	zero := jsonx.Float(0)
	const message = "value.startsWith is not a function"
	_, err := pricing.DecimalStringIsZero(zero)
	requireTypeError(t, err, message)
	_, err = pricing.DivideDecimalString(zero, "1000000")
	requireTypeError(t, err, message)
	_, err = pricing.ParseDecimalString(zero, "decimal")
	requireTypeError(t, err, message)
	_, err = pricing.AddDecimalStrings(zero, "1")
	requireTypeError(t, err, message)
	_, err = pricing.PerMillionTokenRates(jsonx.NewObject(jsonx.M("input_tokens", zero)))
	requireTypeError(t, err, message)
}

func TestPricingTreatsExplicitUndefinedRateAsMissing(t *testing.T) {
	t.Parallel()
	rates := jsonx.NewObject()
	rates.Define("input_tokens", jsonx.Undefined)
	rates.Set("output_tokens", "1")
	pricingList, err := pricing.New(pricing.Entry{Rates: rates})
	if err != nil {
		t.Fatal(err)
	}
	got, err := pricing.PriceRequest(pricingList, pricing.Context{})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := jsonx.Encode(got.Rates)
	if err != nil || string(encoded) != `{"output_tokens":"1"}` {
		t.Errorf("rates %s, %v", encoded, err)
	}

	nullRates := jsonx.NewObject(jsonx.M("input_tokens", nil), jsonx.M("output_tokens", "1"))
	_, err = pricing.NewEntry(nullRates, nil)
	requireTypeError(t, err, "price vector.input_tokens must be a decimal string: null")

	emptyRates := jsonx.NewObject()
	emptyRates.Define("input_tokens", jsonx.Undefined)
	if _, err := pricing.NewEntry(emptyRates, nil); err == nil || err.Error() != "price vector must contain at least one rate" {
		t.Errorf("only undefined: %v", err)
	}
}
