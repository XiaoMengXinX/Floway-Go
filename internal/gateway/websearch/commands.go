package websearch

import (
	"fmt"
	"slices"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaialphasearch"
)

const (
	DefaultSearchContextSize                  = "medium"
	UnsupportedLocalWebSearchFeatureErrorName = "UnsupportedLocalWebSearchFeatureError"
	supportedScalarCommand                    = "response_length"
	maxSearchSnippetChars                     = 2048
)

var ContextSizeToMaxResults = map[string]int{"low": 10, "medium": 20, "high": 40}

func IsSearchContextSize(value j.Value) bool { return openaialphasearch.IsContextSize(value) }

func IsSearchResponseLength(value j.Value) bool { return openaialphasearch.IsResponseLength(value) }

func MaxResultsForContextSize(size string) int {
	return ContextSizeToMaxResults[firstNonempty(size, DefaultSearchContextSize)]
}

func MaxResultsForResponseLength(length string) int {
	switch length {
	case "short":
		return 10
	case "long":
		return 40
	}
	return 20
}

var supportedKeys = []string{"search_query", "image_query", "open", "find"}
var localSupportedCommandFields = map[string][]string{
	"search_query": {"q", "recency", "domains"},
	"image_query":  {"q", "recency", "domains"},
	"open":         {"ref_id"},
	"find":         {"ref_id", "pattern"},
}

type UnsupportedLocalWebSearchFeatureError struct{ Path string }

func NewUnsupportedLocalWebSearchFeatureError(path string) *UnsupportedLocalWebSearchFeatureError {
	return &UnsupportedLocalWebSearchFeatureError{Path: path}
}

func (e *UnsupportedLocalWebSearchFeatureError) ErrorName() string {
	return UnsupportedLocalWebSearchFeatureErrorName
}

func (e *UnsupportedLocalWebSearchFeatureError) Error() string {
	return "The configured web search backend does not implement OpenAI search feature `" + e.Path + "`."
}

func unsupportedOperationError(property string) error {
	return NewUnsupportedLocalWebSearchFeatureError("commands." + property)
}

func assertObjectHasOnly(value j.Value, allowed []string, path string) error {
	for key, v := range object(value).All() {
		if v != nil && !slices.Contains(allowed, key) {
			return NewUnsupportedLocalWebSearchFeatureError(path + "." + key)
		}
	}
	return nil
}

func AssertLocalWebSearchSupport(commands *j.Object) error {
	for key, value := range commands.All() {
		if value == nil {
			continue
		}
		if key == supportedScalarCommand {
			if !IsSearchResponseLength(value) {
				return unsupportedOperationError(key)
			}
			continue
		}
		if _, ok := localSupportedCommandFields[key]; !ok {
			return unsupportedOperationError(key)
		}
	}
	for _, key := range supportedKeys {
		allowed := localSupportedCommandFields[key]
		for i, item := range array(commands.Field(key)).All() {
			if err := assertObjectHasOnly(item, allowed, fmt.Sprintf("commands.%s[%d]", key, i)); err != nil {
				return err
			}
		}
	}
	return nil
}

type Operation struct {
	Kind                    string
	ArrayIndex              int
	Query                   string
	Domains                 []string
	RecencyDays             *float64
	URL, Pattern            string
	Error, ErrorKind        string
	SubProperty, ActualType string
}

type ParsedOperations struct {
	Kind string
	Ops  []Operation
}

func describeJSONType(v j.Value) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case *j.Array:
		return "array"
	case j.Number:
		if !x.IsRaw() {
			return "number"
		}
	case bool:
		return "boolean"
	case string, j.LazyText:
		return "string"
	}
	if v == j.Undefined {
		return "undefined"
	}
	return "object"
}

func missingArgError(field string) string {
	return "Error: missing required argument \"" + field + "\"."
}

func refIDError(ref string) string {
	return "Error: ref_id must be a fully-qualified URL in the gateway shim (got '" + ref + "'). The gateway shim does not preserve prior-call ids across turns."
}

func parseCommand(key string, i int, entry *j.Object) Operation {
	op := Operation{Kind: key, ArrayIndex: i}
	if key == "search_query" || key == "image_query" {
		op.Kind = "search"
		if key == "image_query" {
			op.Kind = "image-search"
		}
		op.Query = stringField(entry, "q")
		if op.Query == "" {
			op.Error, op.ErrorKind = missingArgError("q"), "missing-arg"
			return op
		}
		if ds := stringsOf(array(entry.Field("domains"))); len(ds) > 0 {
			op.Domains = ds
		}
		if n, ok := j.ReadSafeInteger(entry.Field("recency")); ok && n >= 0 {
			d := float64(n)
			op.RecencyDays = &d
		}
		return op
	}
	op.URL = stringField(entry, "ref_id")
	if key == "find" {
		op.Pattern = stringField(entry, "pattern")
	}
	switch {
	case op.URL == "":
		op.Error, op.ErrorKind = missingArgError("ref_id"), "missing-arg"
	case !isURL(op.URL):
		op.Error, op.ErrorKind = refIDError(op.URL), "invalid-ref"
	case key == "find" && op.Pattern == "":
		op.Error, op.ErrorKind = missingArgError("pattern"), "missing-arg"
	}
	return op
}

func ParseWebSearchOperations(commands *j.Object) ParsedOperations {
	if commands == nil {
		return ParsedOperations{Kind: "malformed"}
	}
	parsed := ParsedOperations{Kind: "ops"}
	for _, key := range supportedKeys {
		v := commands.Field(key)
		if v == nil || v == j.Undefined {
			continue
		}
		a := array(v)
		if a == nil {
			parsed.Ops = append(parsed.Ops, Operation{Kind: "wrong-type", SubProperty: key, ActualType: describeJSONType(v)})
			continue
		}
		for i, item := range a.All() {
			parsed.Ops = append(parsed.Ops, parseCommand(key, i, object(item)))
		}
	}
	for key, v := range commands.All() {
		if v == nil || v == j.Undefined || key == supportedScalarCommand || slices.Contains(supportedKeys, key) {
			continue
		}
		count := 1
		if a := array(v); a != nil {
			count = a.Len()
		}
		for i := range count {
			parsed.Ops = append(parsed.Ops, Operation{Kind: "unsupported", SubProperty: key, ArrayIndex: i})
		}
	}
	return parsed
}
