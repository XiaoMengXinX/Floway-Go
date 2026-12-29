package shared

import (
	"slices"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// MetricIdentity names a time series of an upstream. Labels map to strings,
// numbers, booleans and null.
type MetricIdentity struct {
	Name   string
	Labels *jsonx.Object
}

// MetricObservation is a current value.
type MetricObservation struct {
	MetricIdentity
	Value float64
}

// MetricSample is a value at a time, in Unix milliseconds.
type MetricSample struct {
	MetricIdentity
	Timestamp float64
	Value     float64
}

// NormalizeMetricIdentity validates a name and labels and sorts the labels.
func NormalizeMetricIdentity(name, labels jsonx.Value) (MetricIdentity, error) {
	text, _ := name.(string)
	if text == "" {
		return MetricIdentity{}, jsonx.TypeErrorf("Upstream metric name must be a nonempty string")
	}
	object, ok := labels.(*jsonx.Object)
	if !ok {
		switch value := labels.(type) {
		case jsonx.Number:
			if !value.IsRaw() {
				return MetricIdentity{}, jsonx.TypeErrorf("Upstream metric labels must be an object")
			}
			object = jsonx.NewObject(jsonx.M("rawJSON", value.String()))
		case []byte:
			object = jsonx.NewObject()
			for i, b := range value {
				object.Set(strconv.Itoa(i), jsonx.Int(int64(b)))
			}
		default:
			return MetricIdentity{}, jsonx.TypeErrorf("Upstream metric labels must be an object")
		}
	}
	for _, key := range slices.SortedFunc(slices.Values(object.Keys()), jsonx.Compare) {
		if key == "" {
			return MetricIdentity{}, jsonx.TypeErrorf("Upstream metric label names must be nonempty strings")
		}
		switch value := object.Field(key).(type) {
		case nil, bool, string:
		case jsonx.Number:
			if value.IsRaw() {
				return MetricIdentity{}, jsonx.TypeErrorf("Upstream metric labels must be flat JSON values")
			}
			if _, ok := jsonx.ReadFinite(value); !ok {
				return MetricIdentity{}, jsonx.TypeErrorf("Upstream metric number labels must be finite")
			}
		default:
			return MetricIdentity{}, jsonx.TypeErrorf("Upstream metric labels must be flat JSON values")
		}
	}
	return MetricIdentity{text, sortedMembers(object)}, nil
}

// MetricIdentityKey returns a text that is equal for equal identities.
func MetricIdentityKey(identity MetricIdentity) (string, error) {
	normalized, err := NormalizeMetricIdentity(identity.Name, identity.Labels)
	if err != nil {
		return "", err
	}
	return stringify(jsonx.NewArray(normalized.Name, normalized.Labels)), nil
}

// QuotaDisplay says whether quotas are shown as what remains or what is used.
type QuotaDisplay string

const (
	RemainingQuota QuotaDisplay = "remaining"
	UsedQuota      QuotaDisplay = "used"
)

// QuotaDisplays lists the ways to show quotas.
var QuotaDisplays = []QuotaDisplay{RemainingQuota, UsedQuota}

// Priorities for the choice of the axis in a chart; the highest wins.
const (
	SubscriptionQuotaPriority = 100
	RemainingQuotaPriority    = 90
	IncludedBalancePriority   = 80
	EntitlementPriority       = 70
	ActivityCostPriority      = 60
	ExtraUsagePriority        = 50
	PurchasedBalancePriority  = 40
	UnknownPriority           = 0
)

// MetricDisplay says how to present a time series.
type MetricDisplay struct {
	Name          string
	LabelKey      *string       // nil if the name is not translated
	LabelValues   *jsonx.Object // values to insert into the translation; may be nil
	Unit          string        // "percent", "usd", "credits", "count" or "none"
	AxisPriority  int
	WindowSeconds *float64
	EmptyValue    *float64
	Form          string // "line" or "area"
	// ToDisplayValue converts a stored value.
	ToDisplayValue func(value float64) float64
}

// MetricDisplayOptions are the preferences of the viewer.
type MetricDisplayOptions struct{ QuotaDisplay QuotaDisplay }

// QuotaPercentDisplay completes the display of a quota that is stored as a
// percentage of what remains or what is used.
func QuotaPercentDisplay(options MetricDisplayOptions, stored QuotaDisplay, display MetricDisplay) MetricDisplay {
	display.Unit = "percent"
	display.ToDisplayValue = func(value float64) float64 {
		if options.QuotaDisplay == stored {
			return value
		}
		return 100 - value
	}
	return display
}

func formatMetricIdentity(identity MetricIdentity) string {
	if identity.Labels.Len() == 0 {
		return identity.Name
	}
	labels := make([]string, 0, identity.Labels.Len())
	for key, value := range identity.Labels.All() {
		labels = append(labels, key+"="+stringify(value))
	}
	return identity.Name + "{" + strings.Join(labels, ",") + "}"
}

// MetricSeries holds the samples of one identity.
type MetricSeries struct {
	Identity MetricIdentity
	Samples  []MetricSample
}

// GroupMetricSamples splits samples by identity, in the order of appearance.
func GroupMetricSamples(samples []MetricSample) ([]MetricSeries, error) {
	groups := []MetricSeries{}
	index := map[string]int{}
	for _, sample := range samples {
		key, err := MetricIdentityKey(sample.MetricIdentity)
		if err != nil {
			return nil, err
		}
		i, ok := index[key]
		if !ok {
			i = len(groups)
			index[key] = i
			groups = append(groups, MetricSeries{Identity: sample.MetricIdentity})
		}
		groups[i].Samples = append(groups[i].Samples, sample)
	}
	return groups, nil
}

func rawMetricDisplay(identity MetricIdentity) MetricDisplay {
	return MetricDisplay{
		Name: formatMetricIdentity(identity), Unit: "none", AxisPriority: UnknownPriority, Form: "line",
		ToDisplayValue: func(value float64) float64 { return value },
	}
}

// DisplayedMetricSeries is a series with its presentation.
type DisplayedMetricSeries struct {
	MetricSeries
	Display MetricDisplay
}

// ResolveMetricDisplaySeries groups samples and asks resolve how to present each
// group. If it returns nil, the group is shown as it is stored.
func ResolveMetricDisplaySeries(
	samples []MetricSample, options MetricDisplayOptions,
	resolve func(identity MetricIdentity, options MetricDisplayOptions) *MetricDisplay,
) ([]DisplayedMetricSeries, error) {
	groups, err := GroupMetricSamples(samples)
	if err != nil {
		return nil, err
	}
	displayed := make([]DisplayedMetricSeries, len(groups))
	for i, group := range groups {
		display := resolve(group.Identity, options)
		if display == nil {
			raw := rawMetricDisplay(group.Identity)
			display = &raw
		}
		displayed[i] = DisplayedMetricSeries{group, *display}
	}
	return displayed, nil
}
