// Package pricing models what an upstream charges for a request and does exact
// decimal arithmetic on prices.
//
// Prices, quantities and other decimals are strings in canonical form. Price
// vectors and selectors are JSON objects, since they are stored and exchanged as
// such; they must not be modified once part of a [ModelPricing].
package pricing

import (
	"cmp"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type (
	// BillingMetric is an element of [BillingMetrics].
	BillingMetric = string

	// PriceVector maps billing metrics to the USD price of one unit. A metric
	// without a member has no price.
	PriceVector = *jsonx.Object

	// Selector maps the id of a pricing axis to a coordinate: a non-empty string
	// on an equality axis, {"operator": "gt" | "gte", "value": n} on a threshold
	// axis. Empty and nil select the base price.
	Selector = *jsonx.Object
)

// BillingMetrics lists the metrics in the order in which they are reported. They
// do not overlap: a token counts towards one input or output metric only.
var BillingMetrics = []BillingMetric{
	"input_tokens",
	"input_cache_read_tokens",
	"input_cache_write_tokens",
	"input_cache_write_1h_tokens",
	"input_image_tokens",
	"input_audio_tokens",
	"input_audio_seconds",
	"output_tokens",
	"output_image_tokens",
	"rerank_searches",
}

// AxisKind says how a coordinate on an axis matches a request.
type AxisKind string

const (
	EqualityAxis  AxisKind = "equality"
	ThresholdAxis AxisKind = "threshold"
)

// Axis is a dimension along which prices differ.
type Axis struct {
	ID         string
	Kind       AxisKind
	Label      string
	ContextKey string
}

const (
	serviceTierAxis = "serviceTier"
	inputTokensAxis = "inputTokens"
)

// Axes lists the pricing axes.
var Axes = []Axis{
	{ID: serviceTierAxis, Kind: EqualityAxis, Label: "Service Tier", ContextKey: "serviceTier"},
	{ID: inputTokensAxis, Kind: ThresholdAxis, Label: "Input Tokens", ContextKey: "inputTokens"},
}

func axisByID(id string) (Axis, bool) {
	at := slices.IndexFunc(Axes, func(axis Axis) bool { return axis.ID == id })
	if at < 0 {
		return Axis{}, false
	}
	return Axes[at], true
}

// Entry prices the requests that Selector selects.
type Entry struct {
	Selector Selector // nil for the base entry
	Rates    PriceVector
}

// ModelPricing is the price list of a model. It must not be copied or modified
// after first use.
type ModelPricing struct {
	Entries []Entry

	compiled atomic.Pointer[compiledPricing]
}

// BillableServiceTier returns tier unchanged unless it denotes base pricing, as
// an empty or missing tier, "default" and "standard" do.
func BillableServiceTier(tier string) (billable string, ok bool) {
	switch strings.ToLower(jsonx.Trim(tier)) {
	case "", "default", "standard":
		return "", false
	}
	return tier, true
}

// ParseBillingMetric checks that value is the name of a metric.
func ParseBillingMetric(value jsonx.Value, label string) (BillingMetric, error) {
	if metric, ok := value.(string); ok && slices.Contains(BillingMetrics, metric) {
		return metric, nil
	}
	description, err := stringify(value)
	if err != nil {
		return "", err
	}
	return "", jsonx.TypeErrorf("%s is invalid: %s", label, description)
}

// pricedMetrics returns the known metrics present in rates, in table order.
func pricedMetrics(rates PriceVector) []BillingMetric {
	metrics := []BillingMetric{}
	for _, metric := range BillingMetrics {
		if value, ok := rates.Get(metric); ok && value != jsonx.Undefined {
			metrics = append(metrics, metric)
		}
	}
	return metrics
}

func validateRate(rates PriceVector, metric BillingMetric, path string) error {
	label := path + "." + metric
	value := rates.Field(metric)
	canonical, err := ParseNonNegativeDecimalString(value, label)
	if err != nil {
		return err
	}
	if canonical != value {
		return errors.New(label + " must be canonical: " + jsonx.Quote(canonical))
	}
	return nil
}

func validatePriceVector(rates PriceVector, path string) error {
	metrics := pricedMetrics(rates)
	if len(metrics) == 0 {
		return errors.New(path + " must contain at least one rate")
	}
	for _, metric := range metrics {
		if err := validateRate(rates, metric, path); err != nil {
			return err
		}
	}
	return nil
}

// CanonicalSelector validates a selector and returns it as a new object with
// members in canonical order.
func CanonicalSelector(selector Selector) (Selector, error) {
	keys := selector.Keys()
	slices.SortFunc(keys, jsonx.Compare)
	canonical := jsonx.NewObject()
	for _, id := range keys {
		axis, ok := axisByID(id)
		if !ok {
			return nil, jsonx.RangeErrorf("unknown pricing selector axis: %s", id)
		}
		path := "pricing selector " + id
		coordinate := selector.Field(id)
		if axis.Kind == ThresholdAxis {
			threshold, err := parseThreshold(coordinate, path)
			if err != nil {
				return nil, err
			}
			coordinate = threshold.json()
		} else if text, ok := coordinate.(string); !ok || text == "" {
			return nil, jsonx.RangeErrorf("%s must be a non-empty string", path)
		}
		canonical.Set(id, coordinate)
	}
	return canonical, nil
}

type threshold struct {
	operator string
	value    int64
}

func parseThreshold(coordinate jsonx.Value, path string) (threshold, error) {
	if jsonx.IsRawNumber(coordinate) {
		return threshold{}, jsonx.RangeErrorf("%s has unknown fields: rawJSON", path)
	}
	object, ok := coordinate.(*jsonx.Object)
	if !ok {
		return threshold{}, jsonx.TypeErrorf("%s must be a threshold object", path)
	}
	unknown := slices.DeleteFunc(object.Keys(), func(key string) bool { return key == "operator" || key == "value" })
	if len(unknown) > 0 {
		return threshold{}, jsonx.RangeErrorf("%s has unknown fields: %s", path, strings.Join(unknown, ", "))
	}
	operator, _ := object.String("operator")
	if operator != "gt" && operator != "gte" {
		return threshold{}, jsonx.RangeErrorf(`%s.operator must be "gt" or "gte"`, path)
	}
	number, _ := object.Number("value")
	value, ok := number.SafeInteger()
	if !ok || value <= 0 || number.IsRaw() {
		return threshold{}, jsonx.RangeErrorf("%s.value must be a positive safe integer", path)
	}
	return threshold{operator, value}, nil
}

func (t threshold) json() *jsonx.Object {
	return jsonx.NewObject(jsonx.M("operator", t.operator), jsonx.M("value", jsonx.Int(t.value)))
}

func (t threshold) matches(value float64) bool {
	return value > float64(t.value) || t.operator == "gte" && value == float64(t.value)
}

// CanonicalSelectorKey returns the JSON text of the canonical selector, which
// identifies it in storage.
func CanonicalSelectorKey(selector Selector) (string, error) {
	canonical, err := CanonicalSelector(selector)
	if err != nil {
		return "", err
	}
	return selectorKey(canonical), nil
}

// selectorKey encodes a canonical selector.
func selectorKey(canonical Selector) string {
	// Strings, numbers and objects always encode.
	encoded, _ := jsonx.Encode(canonical)
	return string(encoded)
}

// ParseSelectorKey is the inverse of [CanonicalSelectorKey] and accepts nothing
// but its output.
func ParseSelectorKey(key string) (Selector, error) {
	value, err := jsonx.Parse(key)
	if err != nil {
		return nil, err
	}
	selector, ok := value.(*jsonx.Object)
	if !ok {
		return nil, jsonx.TypeErrorf("pricing selector key must encode an object")
	}
	// Read numbers as doubles, so that one written differently is reported as
	// not canonical rather than as a bad value.
	for _, coordinate := range selector.All() {
		if object, ok := coordinate.(*jsonx.Object); ok {
			if number, ok := object.Number("value"); ok {
				object.Set("value", jsonx.Float(number.Float64()))
			}
		}
	}
	canonical, err := CanonicalSelector(selector)
	if err != nil {
		return nil, err
	}
	if selectorKey(canonical) != key {
		return nil, errors.New("pricing selector key is not canonical")
	}
	return canonical, nil
}

// thresholds returns the threshold coordinates of a canonical selector by axis.
func thresholds(canonical Selector) map[string]threshold {
	coordinates := map[string]threshold{}
	for id, coordinate := range canonical.All() {
		if object, ok := coordinate.(*jsonx.Object); ok {
			operator, _ := object.String("operator")
			value, _ := jsonx.ReadSafeInteger(object.Field("value"))
			coordinates[id] = threshold{operator, value}
		}
	}
	return coordinates
}

// globalScope is the equality scope of selectors without equality coordinate.
const globalScope = "{}"

// equalityScope identifies the equality part of a canonical selector.
func equalityScope(canonical Selector) string {
	equality := jsonx.NewObject()
	for id, coordinate := range canonical.All() {
		if text, ok := coordinate.(string); ok {
			equality.Set(id, text)
		}
	}
	return selectorKey(equality)
}

// NewEntry validates rates and selector. The base entry has no selector.
func NewEntry(rates PriceVector, selector Selector) (Entry, error) {
	if err := validatePriceVector(rates, "price vector"); err != nil {
		return Entry{}, err
	}
	canonical, err := CanonicalSelector(selector)
	if err != nil {
		return Entry{}, err
	}
	if canonical.Len() == 0 {
		canonical = nil
	}
	return Entry{Selector: canonical, Rates: rates}, nil
}

// New returns a validated price list.
func New(entries ...Entry) (*ModelPricing, error) {
	pricing := &ModelPricing{Entries: entries}
	if _, err := pricing.compile(); err != nil {
		return nil, err
	}
	return pricing, nil
}

// objectEntries returns the own enumerable entries of value as JavaScript's
// Object.entries does.
func objectEntries(value jsonx.Value) ([]jsonx.Member, error) {
	if value == nil || value == jsonx.Undefined {
		return nil, jsonx.TypeErrorf("Cannot convert undefined or null to object")
	}
	switch value := value.(type) {
	case *jsonx.Object:
		if value == nil {
			return nil, jsonx.TypeErrorf("Cannot convert undefined or null to object")
		}
		entries := make([]jsonx.Member, 0, value.Len())
		for key, item := range value.All() {
			entries = append(entries, jsonx.M(key, item))
		}
		return entries, nil
	case *jsonx.Array:
		entries := make([]jsonx.Member, 0, value.Len())
		for i, item := range value.All() {
			entries = append(entries, jsonx.M(strconv.Itoa(i), item))
		}
		return entries, nil
	case []byte:
		entries := make([]jsonx.Member, len(value))
		for i, b := range value {
			entries[i] = jsonx.M(strconv.Itoa(i), jsonx.Int(int64(b)))
		}
		return entries, nil
	case string:
		units := jsonx.UTF16Units(value)
		entries := make([]jsonx.Member, len(units))
		for i, unit := range units {
			entries[i] = jsonx.M(strconv.Itoa(i), jsonx.FromUTF16([]uint16{unit}))
		}
		return entries, nil
	case jsonx.Number:
		if value.IsRaw() {
			return []jsonx.Member{jsonx.M("rawJSON", value.String())}, nil
		}
		return nil, nil
	}
	return nil, nil
}

// PerMillionTokenRates converts published prices per million tokens to prices
// per token. Each value is converted like JavaScript's String.
func PerMillionTokenRates(published jsonx.Value) (PriceVector, error) {
	entries, err := objectEntries(published)
	if err != nil {
		return nil, err
	}
	rates := jsonx.NewObject()
	for _, entry := range entries {
		rate, err := DivideDecimalString(entry.Value, "1000000")
		if err != nil {
			return nil, err
		}
		rates.Set(entry.Key, rate)
	}
	return rates, nil
}

// TokenEntry is [NewEntry] for prices per million tokens.
func TokenEntry(published jsonx.Value, selector Selector) (Entry, error) {
	rates, err := PerMillionTokenRates(published)
	if err != nil {
		return Entry{}, err
	}
	return NewEntry(rates, selector)
}

// TokenBase returns a price list with a base price per million tokens only.
func TokenBase(published jsonx.Value) (*ModelPricing, error) {
	entry, err := TokenEntry(published, nil)
	if err != nil {
		return nil, err
	}
	return New(entry)
}

// compiledPricing is a validated price list indexed for lookup.
type compiledPricing struct {
	ratesByKey map[string]PriceVector
	// bands holds the thresholds of each axis and equality scope, highest first.
	bands map[band][]threshold
}

type band struct{ axis, scope string }

// compile validates and indexes the price list, once unless it is invalid.
func (p *ModelPricing) compile() (*compiledPricing, error) {
	if compiled := p.compiled.Load(); compiled != nil {
		return compiled, nil
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	compiled := &compiledPricing{ratesByKey: map[string]PriceVector{}, bands: map[band][]threshold{}}
	for _, entry := range p.Entries {
		selector, err := CanonicalSelector(entry.Selector)
		if err != nil {
			return nil, err
		}
		compiled.ratesByKey[selectorKey(selector)] = entry.Rates
		for axis, limit := range thresholds(selector) {
			at := band{axis, equalityScope(selector)}
			compiled.bands[at] = append(compiled.bands[at], limit)
		}
	}
	for _, limits := range compiled.bands {
		sortDescending(limits)
	}
	p.compiled.Store(compiled)
	return compiled, nil
}

func sortDescending(limits []threshold) {
	slices.SortFunc(limits, func(a, b threshold) int { return cmp.Compare(b.value, a.value) })
}

// Context holds the properties of a request that prices depend on. ServiceTier
// must have passed [BillableServiceTier].
type Context struct {
	ServiceTier *string
	InputTokens *float64
}

// PricedRequest is the price that applies to a request. Rates is nil if the
// model has no pricing.
type PricedRequest struct {
	Selector Selector // canonical, never nil
	Rates    PriceVector
}

// PriceRequest finds the entry for a request. pricing may be nil.
//
// The highest matching threshold, scoped to the service tier or global, is
// combined with the tier. If the price list has no entry for exactly that
// combination, the base price applies, not a lower threshold or the tier alone.
func PriceRequest(pricing *ModelPricing, context Context) (PricedRequest, error) {
	var compiled *compiledPricing
	if pricing != nil {
		var err error
		if compiled, err = pricing.compile(); err != nil {
			return PricedRequest{}, err
		}
	}
	selector := jsonx.NewObject()
	if context.ServiceTier != nil {
		selector.Set(serviceTierAxis, *context.ServiceTier)
	}
	selector, err := CanonicalSelector(selector)
	if err != nil {
		return PricedRequest{}, err
	}
	if compiled == nil {
		return PricedRequest{Selector: selector}, nil
	}
	if context.InputTokens != nil {
		if limit, ok := compiled.highestMatch(inputTokensAxis, equalityScope(selector), *context.InputTokens); ok {
			selector.Set(inputTokensAxis, limit.json())
			if selector, err = CanonicalSelector(selector); err != nil {
				return PricedRequest{}, err
			}
		}
	}
	if rates, ok := compiled.ratesByKey[selectorKey(selector)]; ok {
		return PricedRequest{selector, rates}, nil
	}
	return PricedRequest{jsonx.NewObject(), compiled.ratesByKey[globalScope]}, nil
}

func (c *compiledPricing) highestMatch(axis, scope string, value float64) (threshold, bool) {
	var best threshold
	for _, candidate := range []string{globalScope, scope} {
		limits := c.bands[band{axis, candidate}]
		at := slices.IndexFunc(limits, func(limit threshold) bool { return limit.matches(value) })
		if at >= 0 && limits[at].value > best.value {
			best = limits[at]
		}
	}
	return best, best.value > 0
}
