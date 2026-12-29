// Package shared holds what upstreams, gateway and control plane agree on: the
// validators of upstream configuration, the option catalog, the registry and the
// presentation of metrics.
//
// Data that is stored or sent as JSON with an open shape stays a [*jsonx.Object]
// so that member order and unknown members survive; aliases such as [Model] name
// the shape. The validators return new objects with known members only.
package shared

import (
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// codePoints returns the characters a JavaScript for-of loop visits in a string.
func codePoints(s string) []string {
	units := jsonx.UTF16Units(s)
	out := make([]string, 0, len(units))
	for i := 0; i < len(units); i++ {
		if units[i] >= 0xD800 && units[i] < 0xDC00 && i+1 < len(units) && units[i+1] >= 0xDC00 && units[i+1] <= 0xDFFF {
			out = append(out, string(utf16.DecodeRune(rune(units[i]), rune(units[i+1]))))
			i++
			continue
		}
		out = append(out, jsonx.FromUTF16([]uint16{units[i]}))
	}
	return out
}

func malformed(label, format string, args ...any) error {
	return fmt.Errorf("Malformed %s: %s", label, fmt.Sprintf(format, args...))
}

// stringify is JSON.stringify inside a JavaScript template string.
func stringify(v jsonx.Value) string {
	if v == jsonx.Undefined {
		return "undefined"
	}
	encoded, err := jsonx.Encode(v)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

// typeOf is JavaScript's typeof.
func typeOf(v jsonx.Value) string {
	switch v := v.(type) {
	case bool:
		return "boolean"
	case string:
		return "string"
	case jsonx.Number:
		if v.IsRaw() {
			return "object"
		}
		return "number"
	case *big.Int:
		return "bigint"
	}
	if v == jsonx.Undefined {
		return "undefined"
	}
	return "object"
}

// recordObject returns value as an object. A raw number is the object that
// JSON.rawJSON creates, with the token in its rawJSON member.
func recordObject(value jsonx.Value) (*jsonx.Object, bool) {
	switch value := value.(type) {
	case *jsonx.Object:
		if value == nil {
			return nil, false
		}
		return value, true
	case jsonx.Number:
		if value.IsRaw() {
			return jsonx.NewObject(jsonx.M("rawJSON", value.String())), true
		}
	}
	return nil, false
}

// unknownKeys returns the members of object that are not in known.
func unknownKeys(object *jsonx.Object, known ...string) []string {
	return slices.DeleteFunc(object.Keys(), func(key string) bool { return slices.Contains(known, key) })
}

// oneOf returns v as a string if it is one of values.
func oneOf[S ~string](v jsonx.Value, values []S) (S, bool) {
	text, ok := v.(string)
	return S(text), ok && slices.Contains(values, S(text))
}

// unique drops empty and repeated strings.
func unique(texts []string) []string {
	kept := make([]string, 0, len(texts))
	for _, text := range texts {
		if text != "" && !slices.Contains(kept, text) {
			kept = append(kept, text)
		}
	}
	return kept
}

func toArray[S ~string](texts []S) *jsonx.Array {
	array := jsonx.NewArray()
	for _, text := range texts {
		array.Append(string(text))
	}
	return array
}

// ClientProfiles lists the client profiles an upstream can require.
var ClientProfiles = []string{"claude-code"}

// ClaudeCodeClientProfileOptions are the option overrides of the claude-code
// client profile.
var ClaudeCodeClientProfileOptions = jsonx.NewObject(
	jsonx.M("anthropicMessagesStripBillingAttribution", false),
	jsonx.M("inlineSystem", "rewrite-disallowed"),
)

// IsClientProfile reports whether value names one of [ClientProfiles].
func IsClientProfile(value jsonx.Value) bool {
	_, ok := oneOf(value, ClientProfiles)
	return ok
}

// NormalizeDisabledPublicModelIDs trims the ids and drops empty and repeated ones.
func NormalizeDisabledPublicModelIDs(ids jsonx.Value) ([]string, error) {
	var values []jsonx.Value
	switch ids := ids.(type) {
	case *jsonx.Array:
		values = ids.Items()
	case string:
		for _, part := range codePoints(ids) {
			values = append(values, part)
		}
	default:
		return nil, jsonx.TypeErrorf("ids is not iterable")
	}
	texts := make([]string, 0, len(values))
	for _, id := range values {
		text, ok := id.(string)
		if !ok {
			return nil, fmt.Errorf("disabledPublicModelIds entries must be strings, got %s", typeOf(id))
		}
		texts = append(texts, jsonx.Trim(text))
	}
	return unique(texts), nil
}

// ParseDisabledPublicModelIDsWire validates and normalizes the API field
// disabled_public_model_ids, which may be missing.
func ParseDisabledPublicModelIDsWire(value jsonx.Value) ([]string, error) {
	if value == jsonx.Undefined {
		return []string{}, nil
	}
	ids, ok := value.(*jsonx.Array)
	if !ok {
		return nil, errors.New("disabled_public_model_ids must be an array of strings")
	}
	for _, id := range ids.All() {
		if _, ok := id.(string); !ok {
			return nil, errors.New("disabled_public_model_ids entries must be strings")
		}
	}
	return NormalizeDisabledPublicModelIDs(ids)
}

// UpstreamHueDegrees is the exclusive upper bound of a hue.
const UpstreamHueDegrees = 360

// NormalizeUpstreamHue validates a color hue in degrees.
func NormalizeUpstreamHue(value jsonx.Value) (float64, error) {
	number, ok := value.(jsonx.Number)
	if !ok || number.IsRaw() {
		return 0, fmt.Errorf("upstreamHue must be a number, got %s", typeOf(value))
	}
	hue := number.Float64()
	if hue != float64(int(hue)) || hue < 0 || hue >= UpstreamHueDegrees {
		return 0, fmt.Errorf("upstreamHue must be an integer in [0, 360), got %s", number)
	}
	return hue, nil
}

const maxPathLength = 256

var forbiddenPathSegments = []string{"//", "/./", "/../"}

// ValidateUpstreamPath returns the trimmed path of an upstream URL. Errors start
// with the name of the field.
func ValidateUpstreamPath(raw jsonx.Value, field string) (string, error) {
	text, ok := raw.(string)
	if !ok {
		return "", errors.New(field + " must be a string")
	}
	path := jsonx.Trim(text)
	switch {
	case path == "":
		return "", errors.New(field + " is required")
	case path[0] != '/':
		return "", errors.New(field + ` must start with "/"`)
	case jsonx.UTF16Len(path) > maxPathLength:
		return "", errors.New(field + " is too long")
	}
	for _, segment := range forbiddenPathSegments {
		if strings.Contains(path, segment) {
			return "", errors.New(field + ` must not contain "` + segment + `"`)
		}
	}
	return path, nil
}

// JoinBaseAndPath appends path to baseURL without its trailing slashes.
func JoinBaseAndPath(baseURL, path string) string { return strings.TrimRight(baseURL, "/") + path }
