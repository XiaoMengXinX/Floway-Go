package shared

import (
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// PiThinkingLevels lists the thinking levels of the agent Pi.
var PiThinkingLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

// piLevelPreference lists the levels that can stand for an effort Pi does not
// know, best first. The default effort of a model prefers medium.
var piLevelPreference = []string{"low", "medium", "high", "minimal", "xhigh", "max"}

// PiThinkingLevelMap maps the levels of Pi to the efforts of a model, or to null
// for levels that Pi should not offer. Reasoning is the member of the same name
// of the model's generation info; it may be nil. ok is false if Pi has too few
// levels, which [PiThinkingUnsupported] words.
func PiThinkingLevelMap(reasoning *jsonx.Object) (levels *jsonx.Object, ok bool) {
	levels = jsonx.NewObject()
	for _, level := range PiThinkingLevels {
		levels.Set(level, nil)
	}
	allow := func(names ...string) {
		for _, name := range names {
			levels.Set(name, name)
		}
	}
	adaptive, _ := reasoning.Bool("adaptive")
	hasBudget := reasoning.Field("budget_tokens") != jsonx.Undefined
	canDisable, _ := reasoning.Bool("can_disable")
	effort, _ := reasoning.Object("effort")
	supported, _ := effort.Array("supported")
	switch {
	case supported.Len() > 0:
		if !placeEfforts(levels, supported, effort.Field("default")) {
			return nil, false
		}
		if canDisable {
			levels.Set("off", "none")
			if hasBudget || adaptive {
				levels.Set("off", "off")
			}
		}
		return levels, true
	case hasBudget:
		allow("minimal", "low", "medium", "high")
	case adaptive:
		allow("high")
	default:
		canDisable = true
	}
	if canDisable {
		allow("off")
	}
	return levels, true
}

// placeEfforts assigns each effort to a level: its own if Pi knows it, and a free
// one otherwise.
func placeEfforts(levels *jsonx.Object, supported *jsonx.Array, defaultEffort jsonx.Value) bool {
	var custom []jsonx.Value
	for _, effort := range supported.All() {
		if level, _ := effort.(string); !slices.Contains(PiThinkingLevels, level) {
			if !slices.Contains(custom, effort) {
				custom = append(custom, effort)
			}
		} else if level != "off" {
			levels.Set(level, level)
		}
	}
	place := func(effort jsonx.Value, preference ...string) bool {
		free := slices.IndexFunc(preference, func(level string) bool { return levels.Field(level) == nil })
		if free < 0 {
			return false
		}
		levels.Set(preference[free], effort)
		return true
	}
	if i := slices.Index(custom, defaultEffort); i >= 0 {
		if !place(defaultEffort, append([]string{"medium"}, piLevelPreference...)...) {
			return false
		}
		custom = slices.Delete(custom, i, i+1)
	}
	for _, effort := range custom {
		if !place(effort, piLevelPreference...) {
			return false
		}
	}
	return true
}

// PiThinkingUnsupported says why [PiThinkingLevelMap] failed for a model.
func PiThinkingUnsupported(modelID string) string {
	return "Pi cannot represent all reasoning efforts for model " + modelID
}
