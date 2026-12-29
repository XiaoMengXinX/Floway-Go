package zodx

import (
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/unicode"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// RequestError is Hono's HTTPException: the request cannot even be validated.
type RequestError struct {
	Status  int
	Message string
}

func (e *RequestError) Error() string { return e.Message }

// ErrorName returns "HTTPException".
func (e *RequestError) ErrorName() string { return "HTTPException" }

var (
	quotedString  = regexp.MustCompile(`"(?:\\.|[^"\\])*"`)
	jsonMediaType = regexp.MustCompile(`(?i)^application/([\w.-]+\+)?json$`)
)

// ReadJSONBody returns the value that a JSON body validator checks. That is an
// empty object if the request does not declare a JSON body, and the body is not
// read then. Numbers are doubles, as with JSON.parse. Errors about the content
// are of type [*RequestError]; others come from reading the body.
func ReadJSONBody(r *http.Request) (jsonx.Value, error) {
	contentType := strings.Join(r.Header.Values("Content-Type"), ", ")
	if strings.Contains(quotedString.ReplaceAllString(contentType, ""), ",") {
		return nil, &RequestError{http.StatusBadRequest, "Invalid Content-Type"}
	}
	mediaType, _, _ := strings.Cut(contentType, ";")
	if !jsonMediaType.MatchString(jsonx.Trim(mediaType)) {
		return jsonx.NewObject(), nil
	}
	// The decoder drops a byte order mark and replaces invalid sequences like
	// JavaScript's TextDecoder.
	text, err := io.ReadAll(unicode.UTF8BOM.NewDecoder().Reader(r.Body))
	if err != nil {
		return nil, err
	}
	value, err := ParseJSON(string(text))
	if err != nil {
		return nil, &RequestError{http.StatusBadRequest, "Malformed JSON in request body"}
	}
	return value, nil
}

// ParseJSON is JavaScript's JSON.parse: unlike with [jsonx.Parse], every number
// is a double, infinite if out of range.
func ParseJSON(text string) (jsonx.Value, error) {
	value, err := jsonx.Parse(text)
	if err != nil {
		return nil, err
	}
	return toDoubles(value), nil
}

// toDoubles rounds the raw numbers of a freshly parsed value in place.
func toDoubles(v jsonx.Value) jsonx.Value {
	switch v := v.(type) {
	case jsonx.Number:
		return jsonx.Float(v.Float64())
	case *jsonx.Array:
		for i, item := range v.All() {
			v.Set(i, toDoubles(item))
		}
	case *jsonx.Object:
		for key, value := range v.All() {
			v.Set(key, toDoubles(value))
		}
	}
	return v
}

// QueryValues returns the value that a query validator checks: an object with a
// string for each parameter, or an array of strings for repeated ones.
func QueryValues(rawQuery string) *jsonx.Object {
	values := jsonx.NewObject()
	for pair := range strings.SplitSeq(rawQuery, "&") {
		name, value, _ := strings.Cut(pair, "=")
		if name = decodeQueryText(name); name == "" {
			continue
		}
		value = decodeQueryText(value)
		switch earlier := values.Field(name).(type) {
		case string:
			values.Set(name, jsonx.NewArray(earlier, value))
		case *jsonx.Array:
			earlier.Append(value)
		default:
			values.Set(name, value)
		}
	}
	return values
}

var percentRun = regexp.MustCompile(`(?:%[0-9A-Fa-f]{2})+`)

// decodeQueryText keeps percent sequences that are not UTF-8.
func decodeQueryText(text string) string {
	return percentRun.ReplaceAllStringFunc(strings.ReplaceAll(text, "+", " "), func(run string) string {
		decoded, err := url.PathUnescape(run)
		if err != nil || !utf8.ValidString(decoded) {
			return run
		}
		return decoded
	})
}

// FirstMessage returns the message of the first issue, which is all that most
// routes report.
func (e *Error) FirstMessage() string { return e.Issues[0].Message }

// SafeParseFailure returns the JSON form of a failed safeParse, the response of
// routes that report every issue.
func (e *Error) SafeParseFailure() *jsonx.Object {
	return jsonx.NewObject(
		jsonx.M("success", false),
		jsonx.M("error", jsonx.NewObject(jsonx.M("name", e.ErrorName()), jsonx.M("message", e.Error()))),
	)
}
