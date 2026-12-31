package shared

import (
	"fmt"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Epoch1UpstreamOptionIDs is the fixed option catalog exposed to schema-v1
// plugin code. It must not follow additions to the current Go option catalog.
var Epoch1UpstreamOptionIDs = []string{
	"vendorDialect", "usageCachedTokensAccounting", "stripPromptCacheKey", "onClientDisconnect",
	"instructionRole", "inlineSystem", "emptyToolsToolChoiceNone", "openaiChatCompletionsCustomTools",
	"openaiResponsesCompaction", "openaiResponsesWebSearch", "openaiResponsesImageGeneration",
	"openaiResponsesCollaboration", "openaiResponsesCustomTools", "openaiResponsesAgentMessages",
	"openaiResponsesStandaloneToolOutput", "openaiResponsesNullUnresolvedFunctionCallNamespace",
	"openaiResponsesStore", "openaiResponsesPersistentEffort", "anthropicMessagesWebSearch",
	"anthropicMessagesStripBillingAttribution", "geminiGenerateContentWebSearch", "geminiGenerateContentUrlContext",
}

var dialectFields = [...]string{
	"openaiChatCompletionsMaxTokensParam", "openaiChatCompletionsDisableThinkingStyle",
	"openaiChatCompletionsJsonSchemaFallback", "openaiChatCompletionsStrictFieldWhitelist",
	"openaiResponsesDisableThinkingStyle",
}

var dialectValues = map[string][5]string{
	"standard": {"max_completion_tokens", "effort-none", "native", "none", "effort-none"},
	"deepseek": {"max_tokens", "deepseek-thinking-disabled", "downgrade-json-object", "none", "effort-none"},
	"qwen":     {"max_tokens", "qwen-enable-thinking-false", "native", "none", "enable-thinking-false"},
	"mistral":  {"max_tokens", "effort-none", "native", "mistral", "effort-none"},
}

// ExpandEpoch1Dialect converts an explicitly supplied composite override to all
// five atomic dimensions. Omitted dialects remain omitted, so sparse overrides
// continue to inherit their lower-priority layer.
func ExpandEpoch1Dialect(options Options) (Options, error) {
	if options == nil {
		return nil, nil
	}
	out := options.ShallowCopy()
	value, exists := out.Get("vendorDialect")
	if !exists || value == jsonx.Undefined {
		out.Delete("vendorDialect")
		return out, nil
	}
	dialect, ok := value.(string)
	values, valid := dialectValues[dialect]
	if !ok || !valid {
		return nil, fmt.Errorf("Invalid epoch 1 vendorDialect: %v", value)
	}
	for i, field := range dialectFields {
		if explicit, exists := out.Get(field); exists && explicit != jsonx.Undefined && explicit != values[i] {
			return nil, fmt.Errorf("Conflicting epoch 1 vendorDialect and %s", field)
		}
		out.Set(field, values[i])
	}
	out.Delete("vendorDialect")
	return out, nil
}

// ProjectEpoch1Dialect converts only complete representable tuples. In
// particular, a partial atomic override cannot safely be projected as an
// explicit legacy override because it would override inherited dimensions.
func ProjectEpoch1Dialect(options Options) (Options, error) {
	if options == nil {
		return nil, nil
	}
	out := options.ShallowCopy()
	present := 0
	var values [5]string
	for i, field := range dialectFields {
		if value, exists := out.Get(field); exists && value != jsonx.Undefined {
			present++
			values[i], _ = value.(string)
		}
		out.Delete(field)
	}
	if present == 0 {
		return out, nil
	}
	if present == len(dialectFields) {
		for _, dialect := range []string{"standard", "deepseek", "qwen", "mistral"} {
			if dialectValues[dialect] == values {
				if previous, exists := out.Get("vendorDialect"); exists && previous != jsonx.Undefined && previous != dialect {
					return nil, fmt.Errorf("Conflicting epoch 1 vendorDialect projection")
				}
				out.Set("vendorDialect", dialect)
				return out, nil
			}
		}
	}
	return nil, fmt.Errorf("Atomic protocol options cannot be represented by epoch 1 vendorDialect")
}

func ResolveEpoch1EffectiveOptions(defaults Options, layers ...Options) Options {
	effective := jsonx.NewObject()
	for _, id := range slices.SortedFunc(slices.Values(Epoch1UpstreamOptionIDs), jsonx.Compare) {
		effective.Set(id, defaults.Field(id))
		for _, layer := range layers {
			if value, ok := layer.Get(id); ok && value != jsonx.Undefined {
				effective.Set(id, value)
			}
		}
	}
	return effective
}

func ValidateEpoch1OptionOverrides(value jsonx.Value, messages OptionOverrideMessages) (Options, error) {
	overrides, ok := recordObject(value)
	if !ok {
		return nil, fmt.Errorf("%s", messages.NotObject)
	}
	var unknown []string
	for id, value := range overrides.All() {
		if !slices.Contains(Epoch1UpstreamOptionIDs, id) {
			unknown = append(unknown, id)
			continue
		}
		if id == "vendorDialect" {
			dialect, ok := value.(string)
			if _, valid := dialectValues[dialect]; !ok || !valid {
				return nil, fmt.Errorf("%s", messages.InvalidValue(id, "must be one of standard, deepseek, qwen, mistral"))
			}
			continue
		}
		index := slices.Index(UpstreamOptionIDs, id)
		if index < 0 {
			return nil, fmt.Errorf("Missing epoch 1 option definition %s", id)
		}
		if reason := DescribeOptionValueError(UpstreamOptionSpecs[index], value); reason != "" {
			return nil, fmt.Errorf("%s", messages.InvalidValue(id, reason))
		}
	}
	if len(unknown) > 0 {
		return nil, fmt.Errorf("%s", messages.UnknownIDs(unknown))
	}
	return sortedMembers(overrides), nil
}

func NormalizeEpoch1OptionOverrides(value jsonx.Value) (Options, error) {
	return ValidateEpoch1OptionOverrides(value, OptionOverrideMessages{
		NotObject:    "optionOverrides must be an object",
		InvalidValue: func(id, reason string) string { return `optionOverrides["` + id + `"] ` + reason },
		UnknownIDs:   func(ids []string) string { return "Unknown optionOverrides ids: " + strings.Join(ids, ", ") },
	})
}

func ParseEpoch1OptionOverridesWire(value jsonx.Value) (Options, error) {
	return ValidateEpoch1OptionOverrides(value, OptionOverrideMessages{
		NotObject:    "option_overrides must be an object",
		InvalidValue: func(id, reason string) string { return "option_overrides." + id + " " + reason },
		UnknownIDs:   func(ids []string) string { return "Unknown option_overrides ids: " + strings.Join(ids, ", ") },
	})
}
