package contracts

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsregexp"
)

// SettingsScope is where a client setting is made. DefaultScope is the source of
// settings that nobody made.
type SettingsScope string

const (
	DefaultScope SettingsScope = "default"
	GlobalScope  SettingsScope = "global"
	UserScope    SettingsScope = "user"
	KeyScope     SettingsScope = "key"
)

// ClientSettingsOverrideScopes lists the scopes, later ones taking precedence.
var ClientSettingsOverrideScopes = []SettingsScope{GlobalScope, UserScope, KeyScope}

// StreamingHTTPProtocol is a protocol with streaming responses over HTTP.
type StreamingHTTPProtocol string

// StreamingHTTPProtocols lists the protocols.
var StreamingHTTPProtocols = []StreamingHTTPProtocol{
	"openaiResponses", "openaiChatCompletions", "anthropicMessages", "geminiGenerateContent", "openaiCompletions",
	"openaiAudioSpeech", "openaiAudioTranscriptions",
}

var (
	// StreamItemSerializationValues lists the values of StreamItemSerialization.
	StreamItemSerializationValues = []string{"auto", "always"}
	// AnthropicMessagesCacheTTLValues lists the values of AnthropicMessagesCacheTTL.
	AnthropicMessagesCacheTTLValues               = []string{"off", "5m", "1h"}
	OpenAIChatCompletionsReasoningTextFieldValues = []string{"reasoning_text", "reasoning_content", "reasoning"}
	OpenAIChatCompletionsRoundTripSidecarValues   = []string{"reasoning_details", "reasoning_opaque", "thinking_blocks", "off"}
)

// Bounds of a retention other than 0, which has to be a multiple of the step.
const (
	OpenAIResponsesRetentionStepSeconds = 86400
	OpenAIResponsesRetentionMinSeconds  = 86400
	OpenAIResponsesRetentionMaxSeconds  = 315360000
)

// DefaultCodexAutoApprovalPattern is the suggested first pattern.
const DefaultCodexAutoApprovalPattern = "codex-auto-review"

// IsOpenAIResponsesRetentionSeconds reports whether value is a valid retention.
func IsOpenAIResponsesRetentionSeconds(value jsonx.Value) bool {
	number, isNumber := value.(jsonx.Number)
	if !isNumber || number.IsRaw() {
		return false
	}
	seconds, ok := number.SafeInteger()
	return ok && (seconds == 0 || seconds >= OpenAIResponsesRetentionMinSeconds &&
		seconds <= OpenAIResponsesRetentionMaxSeconds && seconds%OpenAIResponsesRetentionStepSeconds == 0)
}

func wholeMatch(pattern string) string { return "^(?:" + pattern + ")$" }

// IsValidCodexAutoApprovalPattern reports whether pattern is a JavaScript
// regular expression, also when completed to match a whole text.
func IsValidCodexAutoApprovalPattern(pattern string) bool {
	if jsonx.Trim(pattern) == "" {
		return false
	}
	for _, source := range []string{pattern, wholeMatch(pattern)} {
		if _, err := jsregexp.Compile(source, ""); err != nil {
			return false
		}
	}
	return true
}

// CodexAutoApprovalMatch is a slug and the pattern it matches as a whole.
type CodexAutoApprovalMatch struct {
	PatternIndex int
	Slug         string
}

// MatchCodexAutoApprovalModel returns the first slug that matches the first
// pattern possible, or nil. Patterns after that are not looked at.
func MatchCodexAutoApprovalModel(ctx context.Context, slugs, patterns []string) (*CodexAutoApprovalMatch, error) {
	var match *CodexAutoApprovalMatch
	err := visitModelMatches(ctx, slugs, patterns, func(i int, slug string) bool {
		match = &CodexAutoApprovalMatch{i, slug}
		return false
	})
	return match, err
}

type ModelPatternMatch struct {
	PatternIndex int
	ModelID      string
}

// MatchModelPatterns returns distinct model IDs in pattern and catalog order.
func MatchModelPatterns(ctx context.Context, slugs, patterns []string) ([]ModelPatternMatch, error) {
	var matches []ModelPatternMatch
	seen := map[string]bool{}
	err := visitModelMatches(ctx, slugs, patterns, func(i int, slug string) bool {
		if !seen[slug] {
			matches = append(matches, ModelPatternMatch{i, slug})
			seen[slug] = true
		}
		return true
	})
	return matches, err
}

func visitModelMatches(ctx context.Context, slugs, patterns []string, visit func(int, string) bool) error {
	for i, pattern := range patterns {
		expression, err := jsregexp.Compile(wholeMatch(pattern), "")
		if err != nil {
			return err
		}
		for _, slug := range slugs {
			matched, err := expression.Test(ctx, slug)
			if err != nil {
				return err
			}
			if matched && !visit(i, slug) {
				return nil
			}
		}
	}
	return nil
}

// SelectCodexAutoApprovalModel returns the slug of
// [MatchCodexAutoApprovalModel], if any.
func SelectCodexAutoApprovalModel(ctx context.Context, slugs, patterns []string) (slug string, ok bool, err error) {
	match, err := MatchCodexAutoApprovalModel(ctx, slugs, patterns)
	if match == nil {
		return "", false, err
	}
	return match.Slug, true, nil
}

// ClientSettingsOverrides are the settings made in one scope. Nil fields are
// inherited.
type ClientSettingsOverrides struct {
	OpenAIChatCompletionsNormalizeSameProtocolReasoning *bool
	OpenAIChatCompletionsRoundTripSidecar               *string
	OpenAIChatCompletionsReasoningTextField             *string
	RandomizeUpstreams                                  *bool
	OpenAIResponsesRetentionSeconds                     *int64
	EarlyStreamResponse                                 *EarlyStreamOverride
	StreamItemSerialization                             *string // see StreamItemSerializationValues
	OpenAIResponsesPingKeepAlive                        *bool
	AnthropicMessagesCacheTTL                           *string  // see AnthropicMessagesCacheTTLValues
	CodexAutoApprovalModels                             []string // patterns; not nil if empty but set
	AnthropicMessagesSafeguardsModels                   []string // patterns; not nil if empty but set
}

// EarlyStreamOverride is a setting for all protocols or, if PerProtocol is not
// nil, for some of them.
type EarlyStreamOverride struct {
	All         bool
	PerProtocol map[StreamingHTTPProtocol]bool
}

// Mode returns "all" or "per-protocol".
func (o EarlyStreamOverride) Mode() string {
	if o.PerProtocol != nil {
		return "per-protocol"
	}
	return "all"
}

// normalizeProtocolOverride returns nil for a setting that sets nothing.
func normalizeProtocolOverride(override *EarlyStreamOverride) *EarlyStreamOverride {
	if override == nil {
		return nil
	}
	protocols := maps.Clone(override.PerProtocol)
	if protocols != nil {
		maps.DeleteFunc(protocols, func(p StreamingHTTPProtocol, _ bool) bool { return !slices.Contains(StreamingHTTPProtocols, p) })
		if len(protocols) == 0 {
			return nil
		}
	}
	return &EarlyStreamOverride{override.All, protocols}
}

// Normalize returns a copy without settings that set nothing. Values are not
// checked.
func (o ClientSettingsOverrides) Normalize() ClientSettingsOverrides {
	o.EarlyStreamResponse = normalizeProtocolOverride(o.EarlyStreamResponse)
	o.CodexAutoApprovalModels = slices.Clone(o.CodexAutoApprovalModels)
	o.AnthropicMessagesSafeguardsModels = slices.Clone(o.AnthropicMessagesSafeguardsModels)
	return o
}

// Object returns the JSON form, normalized.
func (o ClientSettingsOverrides) Object() *jsonx.Object {
	object := jsonx.NewObject()
	set(object, "randomizeUpstreams", o.RandomizeUpstreams, func(v bool) jsonx.Value { return v })
	set(object, "openaiResponsesRetentionSeconds", o.OpenAIResponsesRetentionSeconds, func(v int64) jsonx.Value { return jsonx.Int(v) })
	set(object, "earlyStreamResponse", normalizeProtocolOverride(o.EarlyStreamResponse), func(v EarlyStreamOverride) jsonx.Value {
		override := jsonx.NewObject(jsonx.M("mode", v.Mode()))
		if v.PerProtocol == nil {
			override.Set("value", v.All)
			return override
		}
		protocols := jsonx.NewObject()
		for _, protocol := range StreamingHTTPProtocols {
			if value, ok := v.PerProtocol[protocol]; ok {
				protocols.Set(string(protocol), value)
			}
		}
		override.Set("protocols", protocols)
		return override
	})
	set(object, "streamItemSerialization", o.StreamItemSerialization, func(v string) jsonx.Value { return v })
	set(object, "openaiResponsesPingKeepAlive", o.OpenAIResponsesPingKeepAlive, func(v bool) jsonx.Value { return v })
	set(object, "anthropicMessagesCacheTtl", o.AnthropicMessagesCacheTTL, func(v string) jsonx.Value { return v })
	if o.AnthropicMessagesSafeguardsModels != nil {
		object.Set("anthropicMessagesSafeguardsModels", stringArray(o.AnthropicMessagesSafeguardsModels))
	}
	set(object, "openaiChatCompletionsReasoningTextField", o.OpenAIChatCompletionsReasoningTextField, func(v string) jsonx.Value { return v })
	set(object, "openaiChatCompletionsRoundTripSidecar", o.OpenAIChatCompletionsRoundTripSidecar, func(v string) jsonx.Value { return v })
	set(object, "openaiChatCompletionsNormalizeSameProtocolReasoning", o.OpenAIChatCompletionsNormalizeSameProtocolReasoning, func(v bool) jsonx.Value { return v })
	if o.CodexAutoApprovalModels != nil {
		object.Set("codexAutoApprovalModels", stringArray(o.CodexAutoApprovalModels))
	}
	return object
}

// set adds a member unless value is nil.
func set[T any](object *jsonx.Object, key string, value *T, convert func(T) jsonx.Value) {
	if value != nil {
		object.Set(key, convert(*value))
	}
}

func stringArray(texts []string) *jsonx.Array {
	array := jsonx.NewArray()
	for _, text := range texts {
		array.Append(text)
	}
	return array
}

// Serialize returns the text to store. ok is false if nothing is set.
func (o ClientSettingsOverrides) Serialize() (text string, ok bool) {
	object := o.Object()
	if object.Len() == 0 {
		return "", false
	}
	return encodeJSON(object), true
}

var clientSettingsKeys = []string{
	"randomizeUpstreams", "openaiResponsesRetentionSeconds", "earlyStreamResponse", "streamItemSerialization",
	"openaiResponsesPingKeepAlive", "anthropicMessagesCacheTtl",
	"anthropicMessagesSafeguardsModels", "openaiChatCompletionsReasoningTextField", "openaiChatCompletionsRoundTripSidecar", "openaiChatCompletionsNormalizeSameProtocolReasoning", "codexAutoApprovalModels",
}

func settingsError(path, format string, args ...any) error {
	return jsonx.TypeErrorf("clientSettings%s %s", path, fmt.Sprintf(format, args...))
}

func rejectUnknownFields(object *jsonx.Object, path string, known ...string) error {
	for key := range object.All() {
		if !slices.Contains(known, key) {
			return settingsError(path, "has unknown field '%s'", key)
		}
	}
	return nil
}

// ParseClientSettingsOverrides validates the JSON form of
// [ClientSettingsOverrides] and normalizes it.
func ParseClientSettingsOverrides(value jsonx.Value) (ClientSettingsOverrides, error) {
	object, ok := value.(*jsonx.Object)
	if !ok {
		return ClientSettingsOverrides{}, settingsError("", "must be an object")
	}
	if err := rejectUnknownFields(object, "", clientSettingsKeys...); err != nil {
		return ClientSettingsOverrides{}, err
	}
	var o ClientSettingsOverrides
	for _, key := range clientSettingsKeys {
		raw, ok := object.Get(key)
		if !ok || raw == jsonx.Undefined {
			continue
		}
		var err error
		switch path := "." + key; key {
		case "randomizeUpstreams":
			o.RandomizeUpstreams, err = parseBoolean(raw, path)
		case "openaiResponsesRetentionSeconds":
			if !IsOpenAIResponsesRetentionSeconds(raw) {
				err = settingsError(path, "must be 0 or a whole-day integer from %d to %d",
					OpenAIResponsesRetentionMinSeconds, OpenAIResponsesRetentionMaxSeconds)
				break
			}
			seconds, _ := jsonx.ReadSafeInteger(raw)
			o.OpenAIResponsesRetentionSeconds = &seconds
		case "earlyStreamResponse":
			o.EarlyStreamResponse, err = parseEarlyStreamOverride(raw)
		case "streamItemSerialization":
			o.StreamItemSerialization, err = parseChoice(raw, path, StreamItemSerializationValues)
		case "openaiResponsesPingKeepAlive":
			o.OpenAIResponsesPingKeepAlive, err = parseBoolean(raw, path)
		case "anthropicMessagesCacheTtl":
			o.AnthropicMessagesCacheTTL, err = parseChoice(raw, path, AnthropicMessagesCacheTTLValues)
		case "openaiChatCompletionsReasoningTextField":
			o.OpenAIChatCompletionsReasoningTextField, err = parseChoice(raw, path, OpenAIChatCompletionsReasoningTextFieldValues)
		case "openaiChatCompletionsRoundTripSidecar":
			o.OpenAIChatCompletionsRoundTripSidecar, err = parseChoice(raw, path, OpenAIChatCompletionsRoundTripSidecarValues)
		case "openaiChatCompletionsNormalizeSameProtocolReasoning":
			o.OpenAIChatCompletionsNormalizeSameProtocolReasoning, err = parseBoolean(raw, path)
		case "codexAutoApprovalModels":
			o.CodexAutoApprovalModels, err = parsePatterns(raw, path)
		case "anthropicMessagesSafeguardsModels":
			o.AnthropicMessagesSafeguardsModels, err = parsePatterns(raw, path)
		}
		if err != nil {
			return ClientSettingsOverrides{}, err
		}
	}
	return o, nil
}

func parseBoolean(raw jsonx.Value, path string) (*bool, error) {
	value, ok := raw.(bool)
	if !ok {
		return nil, settingsError(path, "must be a boolean")
	}
	return &value, nil
}

func parseChoice(raw jsonx.Value, path string, choices []string) (*string, error) {
	value, ok := oneOf(raw, choices)
	if !ok {
		return nil, settingsError(path, "must be one of %s", join(choices, ", "))
	}
	return &value, nil
}

func parsePatterns(raw jsonx.Value, path string) ([]string, error) {
	array, ok := raw.(*jsonx.Array)
	if !ok {
		return nil, settingsError(path, "must be an array")
	}
	patterns := make([]string, 0, array.Len())
	for i, item := range array.All() {
		pattern, ok := item.(string)
		if !ok || !IsValidCodexAutoApprovalPattern(pattern) {
			return nil, settingsError(fmt.Sprintf("%s[%d]", path, i), "must be a non-empty regular expression")
		}
		patterns = append(patterns, pattern)
	}
	return patterns, nil
}

func parseEarlyStreamOverride(raw jsonx.Value) (*EarlyStreamOverride, error) {
	const path = ".earlyStreamResponse"
	object, ok := raw.(*jsonx.Object)
	if !ok {
		return nil, settingsError(path, "must be an object")
	}
	switch object.Field("mode") {
	case "all":
		if err := rejectUnknownFields(object, path, "mode", "value"); err != nil {
			return nil, err
		}
		value, err := parseBoolean(object.Field("value"), path+".value")
		if err != nil {
			return nil, err
		}
		return &EarlyStreamOverride{All: *value}, nil
	case "per-protocol":
		if err := rejectUnknownFields(object, path, "mode", "protocols"); err != nil {
			return nil, err
		}
		protocols, ok := object.Object("protocols")
		if !ok {
			return nil, settingsError(path+".protocols", "must be an object")
		}
		values := map[StreamingHTTPProtocol]bool{}
		for key, raw := range protocols.All() {
			protocol, ok := oneOf(key, StreamingHTTPProtocols)
			if !ok {
				return nil, settingsError(path+".protocols", "has unknown protocol '%s'", key)
			}
			value, err := parseBoolean(raw, path+".protocols."+key)
			if err != nil {
				return nil, err
			}
			values[protocol] = *value
		}
		if len(values) == 0 {
			return nil, nil
		}
		return &EarlyStreamOverride{PerProtocol: values}, nil
	}
	return nil, settingsError(path+".mode", "must be 'all' or 'per-protocol'")
}

// ParseStoredClientSettingsOverrides is the inverse of
// [ClientSettingsOverrides.Serialize]. Context says in errors where raw comes
// from.
func ParseStoredClientSettingsOverrides(raw, context string) (ClientSettingsOverrides, error) {
	return parseStored(raw, context, "clientSettings", ParseClientSettingsOverrides)
}

// Sourced is the value of a setting and the scope that provides it.
type Sourced[T any] struct {
	Value  T
	Source SettingsScope
}

// ClientSettings are the settings in effect for a request.
type ClientSettings struct {
	OpenAIChatCompletionsNormalizeSameProtocolReasoning Sourced[bool]
	OpenAIChatCompletionsRoundTripSidecar               Sourced[string]
	OpenAIChatCompletionsReasoningTextField             Sourced[string]
	RandomizeUpstreams                                  Sourced[bool]
	OpenAIResponsesRetentionSeconds                     Sourced[int64]
	EarlyStreamResponse                                 EarlyStreamSetting
	StreamItemSerialization                             Sourced[string]
	OpenAIResponsesPingKeepAlive                        Sourced[bool]
	AnthropicMessagesCacheTTL                           Sourced[string]
	CodexAutoApprovalModels                             Sourced[[]string]
	AnthropicMessagesSafeguardsModels                   Sourced[[]string]
}

// EarlyStreamSetting is a setting with a value for every protocol.
type EarlyStreamSetting struct {
	// PerProtocol is set if the last scope with an override distinguishes
	// protocols. All is meaningless then.
	PerProtocol bool
	All         bool
	Source      SettingsScope
	ByProtocol  map[StreamingHTTPProtocol]Sourced[bool]
}

func defaultClientSettings() ClientSettings {
	return ClientSettings{
		OpenAIChatCompletionsNormalizeSameProtocolReasoning: Sourced[bool]{false, DefaultScope},
		OpenAIChatCompletionsRoundTripSidecar:               Sourced[string]{"reasoning_details", DefaultScope},
		OpenAIChatCompletionsReasoningTextField:             Sourced[string]{"reasoning_text", DefaultScope},
		RandomizeUpstreams:                                  Sourced[bool]{false, DefaultScope},
		OpenAIResponsesRetentionSeconds:                     Sourced[int64]{0, DefaultScope},
		EarlyStreamResponse:                                 uniformEarlyStream(false, DefaultScope),
		StreamItemSerialization:                             Sourced[string]{"auto", DefaultScope},
		OpenAIResponsesPingKeepAlive:                        Sourced[bool]{false, DefaultScope},
		AnthropicMessagesCacheTTL:                           Sourced[string]{"off", DefaultScope},
		CodexAutoApprovalModels:                             Sourced[[]string]{[]string{}, DefaultScope},
		AnthropicMessagesSafeguardsModels:                   Sourced[[]string]{[]string{}, DefaultScope},
	}
}

func uniformEarlyStream(value bool, source SettingsScope) EarlyStreamSetting {
	setting := EarlyStreamSetting{All: value, Source: source, ByProtocol: map[StreamingHTTPProtocol]Sourced[bool]{}}
	for _, protocol := range StreamingHTTPProtocols {
		setting.ByProtocol[protocol] = Sourced[bool]{value, source}
	}
	return setting
}

func (s *Sourced[T]) apply(override *T, source SettingsScope) {
	if override != nil {
		*s = Sourced[T]{*override, source}
	}
}

func (s *EarlyStreamSetting) apply(override *EarlyStreamOverride, source SettingsScope) {
	switch {
	case override == nil:
	case override.PerProtocol == nil:
		*s = uniformEarlyStream(override.All, source)
	default:
		s.PerProtocol, s.All, s.Source = true, false, source
		for _, protocol := range StreamingHTTPProtocols {
			if value, ok := override.PerProtocol[protocol]; ok {
				s.ByProtocol[protocol] = Sourced[bool]{value, source}
			}
		}
	}
}

// ResolveClientSettings combines the overrides of all scopes, each of which may
// be nil.
func ResolveClientSettings(global, user, key *ClientSettingsOverrides) ClientSettings {
	settings := defaultClientSettings()
	for i, layer := range []*ClientSettingsOverrides{global, user, key} {
		if layer == nil {
			continue
		}
		scope := ClientSettingsOverrideScopes[i]
		settings.RandomizeUpstreams.apply(layer.RandomizeUpstreams, scope)
		settings.OpenAIResponsesRetentionSeconds.apply(layer.OpenAIResponsesRetentionSeconds, scope)
		settings.EarlyStreamResponse.apply(layer.EarlyStreamResponse, scope)
		settings.StreamItemSerialization.apply(layer.StreamItemSerialization, scope)
		settings.OpenAIResponsesPingKeepAlive.apply(layer.OpenAIResponsesPingKeepAlive, scope)
		settings.AnthropicMessagesCacheTTL.apply(layer.AnthropicMessagesCacheTTL, scope)
		settings.OpenAIChatCompletionsReasoningTextField.apply(layer.OpenAIChatCompletionsReasoningTextField, scope)
		settings.OpenAIChatCompletionsRoundTripSidecar.apply(layer.OpenAIChatCompletionsRoundTripSidecar, scope)
		settings.OpenAIChatCompletionsNormalizeSameProtocolReasoning.apply(layer.OpenAIChatCompletionsNormalizeSameProtocolReasoning, scope)
		if layer.CodexAutoApprovalModels != nil {
			settings.CodexAutoApprovalModels.apply(&layer.CodexAutoApprovalModels, scope)
		}
		if layer.AnthropicMessagesSafeguardsModels != nil {
			settings.AnthropicMessagesSafeguardsModels.apply(&layer.AnthropicMessagesSafeguardsModels, scope)
		}
	}
	return settings
}

// Object returns the JSON form.
func (s ClientSettings) Object() *jsonx.Object {
	var early *jsonx.Object
	if s.EarlyStreamResponse.PerProtocol {
		early = jsonx.NewObject(jsonx.M("mode", "per-protocol"))
	} else {
		early = jsonx.NewObject(jsonx.M("mode", "all"), jsonx.M("value", s.EarlyStreamResponse.All))
	}
	byProtocol := jsonx.NewObject()
	for _, protocol := range StreamingHTTPProtocols {
		setting := s.EarlyStreamResponse.ByProtocol[protocol]
		byProtocol.Set(string(protocol), sourced(setting.Value, setting.Source))
	}
	early.Set("source", string(s.EarlyStreamResponse.Source))
	early.Set("byProtocol", byProtocol)
	return jsonx.NewObject(
		jsonx.M("randomizeUpstreams", sourced(s.RandomizeUpstreams.Value, s.RandomizeUpstreams.Source)),
		jsonx.M("openaiResponsesRetentionSeconds",
			sourced(jsonx.Int(s.OpenAIResponsesRetentionSeconds.Value), s.OpenAIResponsesRetentionSeconds.Source)),
		jsonx.M("earlyStreamResponse", early),
		jsonx.M("streamItemSerialization", sourced(s.StreamItemSerialization.Value, s.StreamItemSerialization.Source)),
		jsonx.M("openaiResponsesPingKeepAlive",
			sourced(s.OpenAIResponsesPingKeepAlive.Value, s.OpenAIResponsesPingKeepAlive.Source)),
		jsonx.M("anthropicMessagesCacheTtl", sourced(s.AnthropicMessagesCacheTTL.Value, s.AnthropicMessagesCacheTTL.Source)),
		jsonx.M("openaiChatCompletionsReasoningTextField", sourced(s.OpenAIChatCompletionsReasoningTextField.Value, s.OpenAIChatCompletionsReasoningTextField.Source)),
		jsonx.M("openaiChatCompletionsRoundTripSidecar", sourced(s.OpenAIChatCompletionsRoundTripSidecar.Value, s.OpenAIChatCompletionsRoundTripSidecar.Source)),
		jsonx.M("openaiChatCompletionsNormalizeSameProtocolReasoning", sourced(s.OpenAIChatCompletionsNormalizeSameProtocolReasoning.Value, s.OpenAIChatCompletionsNormalizeSameProtocolReasoning.Source)),
		jsonx.M("anthropicMessagesSafeguardsModels",
			sourced(stringArray(s.AnthropicMessagesSafeguardsModels.Value), s.AnthropicMessagesSafeguardsModels.Source)),
		jsonx.M("codexAutoApprovalModels",
			sourced(stringArray(s.CodexAutoApprovalModels.Value), s.CodexAutoApprovalModels.Source)),
	)
}

func sourced(value jsonx.Value, source SettingsScope) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("value", value), jsonx.M("source", string(source)))
}
