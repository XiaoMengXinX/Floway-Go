package contracts

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

// AliasSelection says which target of an alias serves a request.
type AliasSelection string

const (
	FirstAvailable AliasSelection = "first-available" // in the order of declaration
	RandomTarget   AliasSelection = "random"          // all targets, shuffled
)

// AliasRules are settings that an alias imposes on requests, all optional:
//
//	reasoning    {effort: string, budget_tokens: number, adaptive: bool, summary: string}
//	verbosity    string
//	serviceTier  string
type AliasRules = *jsonx.Object

// AliasTarget is a model that an alias stands for.
type AliasTarget struct {
	TargetModelID string
	Rules         AliasRules
	original      *jsonx.Object
	raw           *jsonx.Value
}

// AliasTargetFromObject retains stored fields and their order across edits.
func AliasTargetFromObject(o *jsonx.Object) AliasTarget {
	id, _ := o.String("target_model_id")
	rules, _ := o.Object("rules")
	return AliasTarget{TargetModelID: id, Rules: rules, original: o}
}

// Object returns the JSON form.
func (t AliasTarget) Object() *jsonx.Object {
	if t.original == nil {
		return jsonx.NewObject(jsonx.M("target_model_id", t.TargetModelID), jsonx.M("rules", t.Rules))
	}
	o := t.original.ShallowCopy()
	if id, _ := o.String("target_model_id"); id != t.TargetModelID {
		o.Set("target_model_id", t.TargetModelID)
	}
	if rules, _ := o.Object("rules"); rules != t.Rules {
		o.Set("rules", t.Rules)
	}
	return o
}

// ModelAlias is an additional name for one or more models.
type ModelAlias struct {
	ID                  string
	Name                string // the model id that clients use; may contain slashes
	Kind                shared.ModelKind
	Selection           AliasSelection
	DisplayName         *string
	VisibleInModelsList bool
	Targets             []AliasTarget
	rawTargets          *jsonx.Value
	// AnnouncedMetadata holds limits and generation, each optional, to announce
	// instead of the computed ones. It may be nil.
	AnnouncedMetadata jsonx.Value
	SortOrder         float64
	CreatedAt         string
	UpdatedAt         string
}

// SetTargetsValue preserves the stored JSON shape when editing an alias.
func (a *ModelAlias) SetTargetsValue(value jsonx.Value) {
	list, ok := value.(*jsonx.Array)
	if !ok {
		a.Targets = nil
		a.rawTargets = &value
		return
	}
	a.rawTargets = nil
	a.Targets = make([]AliasTarget, 0, list.Len())
	for _, item := range list.All() {
		target := AliasTarget{raw: &item}
		if obj, ok := item.(*jsonx.Object); ok {
			target = AliasTargetFromObject(obj)
		}
		a.Targets = append(a.Targets, target)
	}
}

// TargetsValue returns the stored targets with any edits applied.
func (a *ModelAlias) TargetsValue() jsonx.Value {
	if a.Targets == nil && a.rawTargets != nil {
		return *a.rawTargets
	}
	list := jsonx.NewArray()
	for _, target := range a.Targets {
		if target.raw != nil && target.TargetModelID == "" && target.Rules == nil {
			list.Append(*target.raw)
		} else {
			list.Append(target.Object())
		}
	}
	return list
}

// AliasRuleBadgeFields lists the fields of [AliasRuleBadge] in order.
var AliasRuleBadgeFields = []string{
	"reasoning.effort", "reasoning.budget_tokens", "reasoning.adaptive", "reasoning.summary", "verbosity", "serviceTier",
}

// AliasRuleBadge describes one rule.
type AliasRuleBadge struct {
	Field string
	Label string
	Value jsonx.Value
}

// AliasRuleBadges describes the rules that are set.
func AliasRuleBadges(rules AliasRules) []AliasRuleBadge {
	reasoning, _ := rules.Object("reasoning")
	badges := []AliasRuleBadge{}
	for _, part := range []struct {
		field  string
		value  jsonx.Value
		before string
		after  string
	}{
		{"reasoning.effort", reasoning.Field("effort"), "", " effort"},
		{"reasoning.budget_tokens", reasoning.Field("budget_tokens"), "", "tok budget"},
		{"reasoning.adaptive", reasoning.Field("adaptive"), "", ""},
		{"reasoning.summary", reasoning.Field("summary"), "summary: ", ""},
		{"verbosity", rules.Field("verbosity"), "", " verbosity"},
		{"serviceTier", rules.Field("serviceTier"), "", " tier"},
	} {
		if part.value == jsonx.Undefined {
			continue
		}
		var label string
		if part.field == "reasoning.adaptive" {
			adaptive, ok := part.value.(bool)
			if !ok {
				continue
			}
			label = "non-adaptive"
			if adaptive {
				label = "adaptive"
			}
		} else {
			label = part.before + zodx.StringOf(part.value) + part.after
		}
		badges = append(badges, AliasRuleBadge{part.field, label, part.value})
	}
	return badges
}

// FormatAliasRulesInline joins the labels of [AliasRuleBadges].
func FormatAliasRulesInline(rules AliasRules) string {
	badges := AliasRuleBadges(rules)
	labels := make([]string, len(badges))
	for i, badge := range badges {
		labels[i] = badge.Label
	}
	return join(labels, ", ")
}

// ComposeAliasDisplayName names a target model together with its rules.
func ComposeAliasDisplayName(targetModelID string, rules AliasRules) string {
	inline := FormatAliasRulesInline(rules)
	if inline == "" {
		return targetModelID
	}
	return targetModelID + " (" + inline + ")"
}
