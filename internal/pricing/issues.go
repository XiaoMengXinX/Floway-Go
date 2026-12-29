package pricing

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// IssueCode identifies a kind of [Issue].
type IssueCode string

const (
	EmptyCatalog              IssueCode = "empty-catalog"
	EmptyRates                IssueCode = "empty-rates"
	InvalidRate               IssueCode = "invalid-rate"
	InvalidSelector           IssueCode = "invalid-selector"
	BaseCount                 IssueCode = "base-count"
	RateMetrics               IssueCode = "rate-metrics"
	DuplicateSelector         IssueCode = "duplicate-selector"
	ThresholdOperatorConflict IssueCode = "threshold-operator-conflict"
)

// Issue is a problem with a price list. Which fields besides Code and Err are
// set depends on the code, as noted.
type Issue struct {
	Code IssueCode
	Err  error

	EntryIndex   int   // EmptyRates, InvalidRate, InvalidSelector, RateMetrics
	EntryIndexes []int // BaseCount, DuplicateSelector, ThresholdOperatorConflict (two)

	Metric         BillingMetric   // InvalidRate
	BaseIndex      int             // RateMetrics
	MissingMetrics []BillingMetric // RateMetrics
	AddedMetrics   []BillingMetric // RateMetrics

	Selector    Selector // DuplicateSelector
	SelectorKey string   // DuplicateSelector

	AxisID string // ThresholdOperatorConflict
	Value  int64  // ThresholdOperatorConflict
}

// Validate returns the error of the first issue, if any.
func (p *ModelPricing) Validate() error {
	if issues := p.Issues(); len(issues) > 0 {
		return issues[0].Err
	}
	return nil
}

// Issues returns every problem with the price list.
func (p *ModelPricing) Issues() []Issue {
	if len(p.Entries) == 0 {
		return []Issue{{Code: EmptyCatalog, Err: errors.New("model pricing must declare at least one entry")}}
	}
	issues, groups := p.entryIssues()

	bases := []int{}
	for _, group := range groups {
		if group.key == globalScope {
			bases = group.entries
		}
	}
	if len(bases) == 1 {
		issues = append(issues, p.metricIssues(bases[0])...)
	} else {
		issues = append(issues, Issue{
			Code: BaseCount, EntryIndexes: bases,
			Err: errors.New("model pricing must declare exactly one base entry"),
		})
	}
	for _, group := range groups {
		if len(group.entries) > 1 {
			issues = append(issues, Issue{
				Code: DuplicateSelector, Selector: group.selector, SelectorKey: group.key, EntryIndexes: group.entries,
				Err: errors.New("duplicate pricing entry selector: " + group.key),
			})
		}
	}
	return append(issues, conflictIssues(groups)...)
}

// selectorGroup is the entries that share a valid selector.
type selectorGroup struct {
	selector Selector // canonical
	key      string
	entries  []int
}

// entryIssues checks each entry by itself and groups those with a valid
// selector, in order of first appearance.
func (p *ModelPricing) entryIssues() (issues []Issue, groups []*selectorGroup) {
	byKey := map[string]*selectorGroup{}
	for i, entry := range p.Entries {
		path := fmt.Sprintf("model pricing entry %d.rates", i)
		metrics := pricedMetrics(entry.Rates)
		if len(metrics) == 0 {
			issues = append(issues, Issue{Code: EmptyRates, EntryIndex: i, Err: errors.New(path + " must contain at least one rate")})
		}
		for _, metric := range metrics {
			if err := validateRate(entry.Rates, metric, path); err != nil {
				issues = append(issues, Issue{Code: InvalidRate, EntryIndex: i, Metric: metric, Err: err})
			}
		}
		selector, err := CanonicalSelector(entry.Selector)
		if err == nil {
			if tier, ok := selector.String(serviceTierAxis); ok {
				if _, billable := BillableServiceTier(tier); !billable {
					err = jsonx.RangeErrorf("pricing selector serviceTier must not denote Base; omit the coordinate instead")
				}
			}
		}
		if err != nil {
			issues = append(issues, Issue{Code: InvalidSelector, EntryIndex: i, Err: err})
			continue
		}
		key := selectorKey(selector)
		group := byKey[key]
		if group == nil {
			group = &selectorGroup{selector: selector, key: key}
			byKey[key] = group
			groups = append(groups, group)
		}
		group.entries = append(group.entries, i)
	}
	return issues, groups
}

// metricIssues compares the metrics of every entry with those of the base.
func (p *ModelPricing) metricIssues(base int) (issues []Issue) {
	want := pricedMetrics(p.Entries[base].Rates)
	for i, entry := range p.Entries {
		got := pricedMetrics(entry.Rates)
		if slices.Equal(got, want) {
			continue
		}
		issues = append(issues, Issue{
			Code: RateMetrics, EntryIndex: i, BaseIndex: base,
			MissingMetrics: without(want, got), AddedMetrics: without(got, want),
			Err: fmt.Errorf("model pricing entry %d.rates must define the same metrics as the base entry (%s)", i, strings.Join(want, ", ")),
		})
	}
	return issues
}

func without(metrics, excluded []BillingMetric) []BillingMetric {
	rest := []BillingMetric{}
	for _, metric := range metrics {
		if !slices.Contains(excluded, metric) {
			rest = append(rest, metric)
		}
	}
	return rest
}

// conflictIssues reports thresholds at the same value but with different
// operators in scopes that can apply to the same request.
func conflictIssues(groups []*selectorGroup) (issues []Issue) {
	type registration struct {
		operator string
		entry    int
	}
	type scopedValues struct {
		band
		byValue map[int64]registration
	}
	var registered []*scopedValues // in order of first registration
	for _, group := range groups {
		coordinates := thresholds(group.selector)
		scope := equalityScope(group.selector)
		for _, axis := range Axes {
			limit, ok := coordinates[axis.ID]
			if !ok {
				continue
			}
			lookup := func(scope string) *scopedValues {
				at := slices.IndexFunc(registered, func(r *scopedValues) bool { return r.band == band{axis.ID, scope} })
				if at < 0 {
					return nil
				}
				return registered[at]
			}
			own := lookup(scope)
			overlapping := []*scopedValues{lookup(globalScope), own}
			if scope == globalScope {
				overlapping = registered
			}
			for _, other := range overlapping {
				if other == nil || other.axis != axis.ID {
					continue
				}
				if previous, ok := other.byValue[limit.value]; ok && previous.operator != limit.operator {
					issues = append(issues, Issue{
						Code: ThresholdOperatorConflict, AxisID: axis.ID, Value: limit.value,
						EntryIndexes: []int{previous.entry, group.entries[0]},
						Err:          fmt.Errorf("conflicting pricing threshold operators for %s at %d in overlapping equality scopes", axis.ID, limit.value),
					})
				}
			}
			if own == nil {
				own = &scopedValues{band{axis.ID, scope}, map[int64]registration{}}
				registered = append(registered, own)
			}
			own.byValue[limit.value] = registration{limit.operator, group.entries[0]}
		}
	}
	return issues
}
