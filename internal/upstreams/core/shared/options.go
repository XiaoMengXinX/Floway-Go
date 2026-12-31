package shared

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Options maps option ids to values. Overrides hold only some of the options.
type Options = *jsonx.Object

// UpstreamOptionGroups lists the groups in which options are presented.
var UpstreamOptionGroups = []string{
	"general", "messagesAndTools", "openaiChatCompletions", "openaiResponses", "anthropicMessages", "geminiGenerateContent",
}

// OptionKind is the type of an option's value.
type OptionKind string

const (
	BooleanOption OptionKind = "boolean"
	EnumOption    OptionKind = "enum"
	NumberOption  OptionKind = "number"
	StringOption  OptionKind = "string"
	// PresetOrStringOption takes {"preset": one of Presets} or {"value": text}.
	PresetOrStringOption   OptionKind = "presetOrString"
	BudgetThresholdsOption OptionKind = "budgetThresholds"
)

// OptionSpec describes an option. Fields after Group apply to some kinds only.
type OptionSpec struct {
	ID    string
	Kind  OptionKind
	Group string

	Values               []string // enum
	Presets              []string // presetOrString
	Integer              bool     // number
	Min, Max             *float64 // number
	IntegerRange         *OptionIntegerRange
	MinLength, MaxLength *int // string, presetOrString; in UTF-16 code units
}

type OptionIntegerRange struct {
	Min, Max int
}

func DefaultBudgetToEffortThresholds() *jsonx.Object {
	return jsonx.NewObject(jsonx.M("lowMax", jsonx.Int(2048)), jsonx.M("mediumMax", jsonx.Int(8192)), jsonx.M("highMax", jsonx.Int(32768)))
}

func booleanOption(id, group string) OptionSpec {
	return OptionSpec{ID: id, Kind: BooleanOption, Group: group}
}

func enumOption(id, group string, values ...string) OptionSpec {
	return OptionSpec{ID: id, Kind: EnumOption, Group: group, Values: values}
}

// UpstreamOptionSpecs is the catalog of options. Defaults depend on the vendor.
var UpstreamOptionSpecs = []OptionSpec{
	enumOption("usageCachedTokensAccounting", "general", "auto", "exclusive"),
	enumOption("usageReasoningTokensAccounting", "general", "auto", "inclusive", "exclusive"),
	booleanOption("stripPromptCacheKey", "general"),
	booleanOption("forceBreakPrefixCache", "general"),
	enumOption("onClientDisconnect", "general", "cancel", "complete"),
	enumOption("instructionRole", "messagesAndTools", "preserve", "system", "developer", "user"),
	enumOption("inlineSystem", "messagesAndTools", "keep", "rewrite-disallowed", "rewrite-all"),
	booleanOption("mergeConsecutiveSameRole", "messagesAndTools"),
	booleanOption("emptyToolsToolChoiceNone", "messagesAndTools"),
	{ID: "minMaxTokens", Kind: NumberOption, Group: "messagesAndTools", Integer: true, Min: new(0.0), Max: new(1000000.0)},
	{ID: "budgetToEffortThresholds", Kind: BudgetThresholdsOption, Group: "messagesAndTools", Min: new(1.0), Max: new(10000000.0)},
	enumOption("openaiChatCompletionsTargetProtocol", "openaiChatCompletions", "auto", "anthropicMessages", "openaiResponses", "geminiGenerateContent"),
	enumOption("openaiChatCompletionsMaxTokensParam", "openaiChatCompletions", "max_completion_tokens", "max_tokens"),
	enumOption("openaiChatCompletionsDisableThinkingStyle", "openaiChatCompletions", "effort-none", "deepseek-thinking-disabled", "qwen-enable-thinking-false"),
	booleanOption("openaiChatCompletionsContinuousUsageStats", "openaiChatCompletions"),
	enumOption("openaiChatCompletionsJsonSchemaFallback", "openaiChatCompletions", "native", "downgrade-json-object"),
	enumOption("openaiChatCompletionsStrictFieldWhitelist", "openaiChatCompletions", "none", "mistral"),
	enumOption("openaiChatCompletionsToolResultMedia", "openaiChatCompletions", "hoist-to-user", "inline"),
	enumOption("openaiChatCompletionsCustomTools", "openaiChatCompletions", "native", "shim"),
	enumOption("openaiResponsesTargetProtocol", "openaiResponses", "auto", "anthropicMessages", "openaiChatCompletions", "geminiGenerateContent"),
	enumOption("openaiResponsesDisableThinkingStyle", "openaiResponses", "effort-none", "enable-thinking-false"),
	enumOption("openaiResponsesCompaction", "openaiResponses", "native", "native-decrypt", "shim"),
	enumOption("openaiResponsesWebSearch", "openaiResponses", "native", "shim"),
	enumOption("openaiResponsesImageGeneration", "openaiResponses", "native", "shim"),
	enumOption("openaiResponsesCollaboration", "openaiResponses", "native", "shim"),
	enumOption("openaiResponsesCustomTools", "openaiResponses", "native", "shim"),
	enumOption("openaiResponsesAgentMessages", "openaiResponses", "native", "shim"),
	enumOption("openaiResponsesStandaloneToolOutput", "openaiResponses", "native", "shim"),
	booleanOption("openaiResponsesNullUnresolvedFunctionCallNamespace", "openaiResponses"),
	enumOption("openaiResponsesStore", "openaiResponses", "preserve", "force-false"),
	{ID: "openaiResponsesPersistentEffort", Kind: PresetOrStringOption, Group: "openaiResponses",
		Presets: []string{"off", "default", "highest"}, MinLength: new(1)},
	enumOption("anthropicMessagesTargetProtocol", "anthropicMessages", "auto", "openaiResponses", "openaiChatCompletions", "geminiGenerateContent"),
	enumOption("anthropicMessagesWebSearch", "anthropicMessages", "native", "shim"),
	enumOption("anthropicMessagesSafeguards", "anthropicMessages", "native", "shim"),
	booleanOption("anthropicMessagesStripBillingAttribution", "anthropicMessages"),
	{ID: "anthropicMessagesFallbackMaxTokens", Kind: PresetOrStringOption, Group: "anthropicMessages", Presets: []string{"auto"}, IntegerRange: &OptionIntegerRange{Min: 1, Max: 1000000}},
	enumOption("geminiGenerateContentTargetProtocol", "geminiGenerateContent", "auto", "openaiChatCompletions", "anthropicMessages", "openaiResponses"),
	enumOption("geminiGenerateContentWebSearch", "geminiGenerateContent", "native", "shim"),
	enumOption("geminiGenerateContentUrlContext", "geminiGenerateContent", "native", "shim"),
	enumOption("geminiGenerateContentMissingThoughtSignature", "geminiGenerateContent", "skip-sentinel", "omit"),
}

// UpstreamOptionIDs lists the ids of [UpstreamOptionSpecs].
var UpstreamOptionIDs = func() []string {
	ids := make([]string, len(UpstreamOptionSpecs))
	for i, spec := range UpstreamOptionSpecs {
		ids[i] = spec.ID
	}
	return ids
}()

// IsKnownUpstreamOptionID reports whether id is in the catalog.
func IsKnownUpstreamOptionID(id string) bool { return slices.Contains(UpstreamOptionIDs, id) }

// DescribeOptionValueError returns why value does not fit spec, or "".
func DescribeOptionValueError(spec OptionSpec, value jsonx.Value) string {
	switch spec.Kind {
	case BooleanOption:
		if _, ok := value.(bool); !ok {
			return "must be a boolean"
		}
	case EnumOption:
		if _, ok := oneOf(value, spec.Values); !ok {
			return "must be one of " + strings.Join(spec.Values, ", ")
		}
	case NumberOption:
		boundedInteger := spec.Integer && spec.Min != nil && spec.Max != nil
		if jsonx.IsRawNumber(value) && !boundedInteger {
			return "must be a finite number"
		}
		number, ok := jsonx.ReadFinite(value)
		switch {
		case !ok:
			return "must be a finite number"
		case spec.Integer && number != math.Trunc(number):
			return "must be an integer"
		}
		if boundedInteger && jsonx.IsRawNumber(value) {
			// Bounded integer fields are ordinary JSON numbers even when their
			// original token uses an exponent or decimal point. Do not rely on
			// rounded float64 for fractional raw tokens.
			if _, exact := jsonx.ReadSafeInteger(value); !exact {
				return "must be an integer"
			}
		}
		switch {
		case spec.Min != nil && number < *spec.Min:
			return "must be >= " + jsonx.FormatFloat(*spec.Min)
		case spec.Max != nil && number > *spec.Max:
			return "must be <= " + jsonx.FormatFloat(*spec.Max)
		}
	case StringOption:
		text, ok := value.(string)
		if !ok {
			return "must be a string"
		}
		return spec.lengthError(text, text)
	case BudgetThresholdsOption:
		record, ok := value.(*jsonx.Object)
		if !ok || record == nil {
			return "must be { lowMax, mediumMax, highMax }"
		}
		if record.Len() != 3 || !record.Has("lowMax") || !record.Has("mediumMax") || !record.Has("highMax") {
			return "must have exact keys lowMax, mediumMax, and highMax"
		}
		if spec.Min == nil || spec.Max == nil {
			return "must have valid budget threshold bounds"
		}
		values := make([]float64, 0, 3)
		for _, key := range []string{"lowMax", "mediumMax", "highMax"} {
			raw := record.Field(key)
			integer, valid := jsonx.ReadSafeInteger(raw)
			n := float64(integer)
			if !valid || n < *spec.Min || n > *spec.Max {
				return fmt.Sprintf("%s must be an integer between %s and %s", key, jsonx.FormatFloat(*spec.Min), jsonx.FormatFloat(*spec.Max))
			}
			values = append(values, n)
		}
		if values[0] >= values[1] || values[1] >= values[2] {
			return "must satisfy lowMax < mediumMax < highMax"
		}
	case PresetOrStringOption:
		object, _ := value.(*jsonx.Object)
		if object.Len() == 1 {
			if preset, ok := object.Get("preset"); ok {
				if _, ok := oneOf(preset, spec.Presets); !ok {
					return "preset must be one of " + strings.Join(spec.Presets, ", ")
				}
				return ""
			}
			if raw, ok := object.Get("value"); ok {
				text, ok := raw.(string)
				if !ok {
					return "value must be a string"
				}
				if spec.IntegerRange != nil {
					trimmed := jsonx.Trim(text)
					n, err := strconv.Atoi(trimmed)
					if err != nil || strconv.Itoa(n) != trimmed || n < spec.IntegerRange.Min || n > spec.IntegerRange.Max {
						return fmt.Sprintf("value must be an integer between %d and %d", spec.IntegerRange.Min, spec.IntegerRange.Max)
					}
					return ""
				}
				if reason := spec.lengthError(jsonx.Trim(text), text); reason != "" {
					return "value " + reason
				}
				return ""
			}
		}
		return "must be { preset: " + strings.Join(spec.Presets, " | ") + " } or { value: string }"
	}
	return ""
}

// lengthError checks the limits against possibly different forms of a text.
func (spec OptionSpec) lengthError(forMin, forMax string) string {
	switch {
	case spec.MinLength != nil && jsonx.UTF16Len(forMin) < *spec.MinLength:
		return fmt.Sprintf("must be at least %d characters", *spec.MinLength)
	case spec.MaxLength != nil && jsonx.UTF16Len(forMax) > *spec.MaxLength:
		return fmt.Sprintf("must be at most %d characters", *spec.MaxLength)
	}
	return ""
}

// OptionOverrideMessages words the errors of [ValidateOptionOverridesRecord].
type OptionOverrideMessages struct {
	NotObject    string
	InvalidValue func(id, reason string) string
	UnknownIDs   func(ids []string) string
}

// ValidateOptionOverridesRecord returns the overrides sorted by id. An invalid
// value is reported before unknown ids.
func ValidateOptionOverridesRecord(value jsonx.Value, messages OptionOverrideMessages) (Options, error) {
	overrides, ok := recordObject(value)
	if !ok {
		return nil, errors.New(messages.NotObject)
	}
	var unknown []string
	for id, value := range overrides.All() {
		i := slices.Index(UpstreamOptionIDs, id)
		if i < 0 {
			unknown = append(unknown, id)
			continue
		}
		if reason := DescribeOptionValueError(UpstreamOptionSpecs[i], value); reason != "" {
			return nil, errors.New(messages.InvalidValue(id, reason))
		}
	}
	if unknown != nil {
		return nil, errors.New(messages.UnknownIDs(unknown))
	}
	canonical := sortedMembers(overrides)
	for id, value := range canonical.All() {
		spec := UpstreamOptionSpecs[slices.Index(UpstreamOptionIDs, id)]
		switch {
		case spec.Kind == NumberOption && spec.Integer && spec.Min != nil && spec.Max != nil:
			integer, _ := jsonx.ReadSafeInteger(value)
			canonical.Set(id, jsonx.Int(integer))
		case spec.Kind == BudgetThresholdsOption:
			record := value.(*jsonx.Object)
			low, _ := jsonx.ReadSafeInteger(record.Field("lowMax"))
			medium, _ := jsonx.ReadSafeInteger(record.Field("mediumMax"))
			high, _ := jsonx.ReadSafeInteger(record.Field("highMax"))
			canonical.Set(id, jsonx.NewObject(jsonx.M("lowMax", jsonx.Int(low)), jsonx.M("mediumMax", jsonx.Int(medium)), jsonx.M("highMax", jsonx.Int(high))))
		case spec.IntegerRange != nil:
			record := value.(*jsonx.Object)
			if text, ok := record.String("value"); ok {
				record.Set("value", jsonx.Trim(text))
			}
		}
	}
	return canonical, nil
}

// sortedMembers returns a deep copy of object with its keys in code unit order.
func sortedMembers(object *jsonx.Object) *jsonx.Object {
	sorted := jsonx.NewObject()
	for _, key := range slices.SortedFunc(slices.Values(object.Keys()), jsonx.Compare) {
		sorted.Set(key, jsonx.Clone(object.Field(key)))
	}
	return sorted
}

// ParseOptionOverridesWire validates the API field option_overrides.
func ParseOptionOverridesWire(value jsonx.Value) (Options, error) {
	return ValidateOptionOverridesRecord(value, OptionOverrideMessages{
		NotObject:    "option_overrides must be an object",
		InvalidValue: func(id, reason string) string { return "option_overrides." + id + " " + reason },
		UnknownIDs:   func(ids []string) string { return "Unknown option_overrides ids: " + strings.Join(ids, ", ") },
	})
}

// NormalizeOptionOverrides validates overrides that are to be stored.
func NormalizeOptionOverrides(overrides jsonx.Value) (Options, error) {
	return ValidateOptionOverridesRecord(overrides, OptionOverrideMessages{
		NotObject:    "optionOverrides must be an object",
		InvalidValue: func(id, reason string) string { return `optionOverrides["` + id + `"] ` + reason },
		UnknownIDs:   func(ids []string) string { return "Unknown optionOverrides ids: " + strings.Join(ids, ", ") },
	})
}

// ResolveEffectiveOptions applies layers of overrides to the defaults of a
// vendor, usually those of the upstream and then those of the model. Layers may
// be nil. The result is sorted by id.
func ResolveEffectiveOptions(defaults Options, layers ...Options) Options {
	effective := jsonx.NewObject()
	for _, id := range slices.SortedFunc(slices.Values(UpstreamOptionIDs), jsonx.Compare) {
		effective.Set(id, defaults.Field(id))
		for _, layer := range layers {
			if value, ok := layer.Get(id); ok && value != jsonx.Undefined {
				effective.Set(id, value)
			}
		}
	}
	return effective
}

// OptionLayer is a set of overrides with the scope that it is attributed to:
// "upstream" or "model".
type OptionLayer struct {
	Scope     string
	Overrides Options
}

// SourcedOption is the value of an option with the scope that provides it, or
// "default".
type SourcedOption struct {
	ID     string
	Value  jsonx.Value
	Source string
}

// ResolveUpstreamOptionsWithSource is [ResolveEffectiveOptions] in catalog order
// with the origin of each value.
func ResolveUpstreamOptionsWithSource(defaults Options, layers ...OptionLayer) []SourcedOption {
	resolved := make([]SourcedOption, len(UpstreamOptionIDs))
	for i, id := range UpstreamOptionIDs {
		resolved[i] = SourcedOption{id, defaults.Field(id), "default"}
		for _, layer := range layers {
			if value, ok := layer.Overrides.Get(id); ok && value != jsonx.Undefined {
				resolved[i].Value, resolved[i].Source = value, layer.Scope
			}
		}
	}
	return resolved
}
