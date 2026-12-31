// Package contracts holds what gateway, control plane and storage agree on:
// client settings, user preferences, model aliases, metrics, request dumps and
// public paths.
//
// Values that are stored or sent as JSON have an Object method for their JSON
// form, and those with an open shape are a [*jsonx.Object] themselves.
package contracts

import (
	"slices"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const (
	SecondsPerDay       = 86400
	MillisecondsPerDay  = 86400000
	RetentionMaxSeconds = 315360000
)

// SensitiveHeaders lists the headers whose values are not shown.
var SensitiveHeaders = []string{
	"api-key", "authorization", "cookie", "proxy-authorization", "set-cookie", "x-api-key", "x-floway-admin-key", "x-floway-session", "x-goog-api-key",
}

// RedactedHeaderValue replaces the value of a sensitive header.
const RedactedHeaderValue = "[redacted]"

// IsSensitiveHeader reports whether name, in any case, is one of
// [SensitiveHeaders].
func IsSensitiveHeader(name string) bool {
	return slices.Contains(SensitiveHeaders, cases.Lower(language.Und).String(name))
}

// WebSearchBackendName names a search service.
type WebSearchBackendName string

const (
	Tavily         WebSearchBackendName = "tavily"
	MicrosoftWebIQ WebSearchBackendName = "microsoft-web-iq"
	Jina           WebSearchBackendName = "jina"
)

// WebSearchBackendNames lists the search services.
var WebSearchBackendNames = []WebSearchBackendName{Tavily, MicrosoftWebIQ, Jina}

// IsWebSearchBackendName reports whether value names a search service.
func IsWebSearchBackendName(value jsonx.Value) bool {
	_, ok := oneOf(value, WebSearchBackendNames)
	return ok
}

// AssertWebSearchBackendName returns value as a name, or a TypeError.
func AssertWebSearchBackendName(value jsonx.Value) (WebSearchBackendName, error) {
	name, ok := oneOf(value, WebSearchBackendNames)
	if ok {
		return name, nil
	}
	text, err := zodx.ToString(value)
	if err != nil {
		return "", err
	}
	return "", jsonx.TypeErrorf("Invalid web search backend: %s", text)
}

// WebSearchDisabled is the backend of a [WebSearchConfig] without search.
const WebSearchDisabled = "disabled"

// WebSearchConfig selects the search service.
type WebSearchConfig struct {
	Backend                 string // a WebSearchBackendName or WebSearchDisabled
	TavilyAPIKey            string
	MicrosoftWebIQAPIKey    string
	JinaAPIKey              string
	PassthroughOpenAISearch PassthroughSearch
}

// PassthroughSearch sends OpenAI searches to a model of an upstream.
type PassthroughSearch struct {
	Enabled    bool
	UpstreamID string
	Model      string
}

// Object returns the JSON form.
func (c WebSearchConfig) Object() *jsonx.Object {
	key := func(value string) *jsonx.Object { return jsonx.NewObject(jsonx.M("apiKey", value)) }
	return jsonx.NewObject(
		jsonx.M("backend", c.Backend),
		jsonx.M("tavily", key(c.TavilyAPIKey)),
		jsonx.M("microsoftWebIq", key(c.MicrosoftWebIQAPIKey)),
		jsonx.M("jina", key(c.JinaAPIKey)),
		jsonx.M("passthroughOpenAiSearch", jsonx.NewObject(
			jsonx.M("enabled", c.PassthroughOpenAISearch.Enabled),
			jsonx.M("upstreamId", c.PassthroughOpenAISearch.UpstreamID),
			jsonx.M("model", c.PassthroughOpenAISearch.Model))),
	)
}

// RuntimeInfo describes where the gateway runs.
type RuntimeInfo struct {
	Kind            string // "node" or "cloudflare"
	RuntimeLocation string
}

// DefaultOffloadLargeRequestFields applies when the site has no override.
func DefaultOffloadLargeRequestFields(runtimeKind string) bool {
	return runtimeKind == "cloudflare"
}

// oneOf returns v as a string if it is one of values.
func oneOf[S ~string](v jsonx.Value, values []S) (S, bool) {
	text, ok := v.(string)
	return S(text), ok && slices.Contains(values, S(text))
}

// join is strings.Join for string types.
func join[S ~string](values []S, separator string) string {
	texts := make([]string, len(values))
	for i, value := range values {
		texts[i] = string(value)
	}
	return strings.Join(texts, separator)
}

// encodeJSON is JSON.stringify for values of the value model.
func encodeJSON(v jsonx.Value) string {
	if v == jsonx.Undefined {
		return "undefined"
	}
	encoded, err := jsonx.Encode(v)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

// parseStored parses JSON from storage with a parser whose errors get context as
// prefix. Name is what context stores.
func parseStored[T any](raw, context, name string, parse func(jsonx.Value) (T, error)) (T, error) {
	var none T
	value, err := zodx.ParseJSON(raw)
	if err != nil {
		return none, jsonx.WithCause(jsonx.TypeErrorf("%s: %s is not valid JSON", context, name), err)
	}
	parsed, err := parse(value)
	if err != nil {
		return none, jsonx.WithCause(jsonx.TypeErrorf("%s: %s", context, err), err)
	}
	return parsed, nil
}
