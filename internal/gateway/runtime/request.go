// Package gwruntime provides HTTP middleware and per-request gateway services.
package gwruntime

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/unicode"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

// Handler leaves application errors to the enclosing route's error handler.
type Handler func(http.ResponseWriter, *http.Request) error

func joinedHeader(h http.Header, name string) string {
	return strings.Join(h.Values(name), ", ")
}

var escapedBytes = regexp.MustCompile("(?:%[a-fA-F0-9]{2})+")

// RequestPath decodes the path for routing, preserving decodeURI's reserved
// characters and %25 escapes.
func RequestPath(r *http.Request) string {
	path := r.URL.EscapedPath()
	if !strings.Contains(path, "%") {
		return path
	}
	return escapedBytes.ReplaceAllStringFunc(path, func(run string) string {
		decoded, _ := url.PathUnescape(run)
		if !utf8.ValidString(decoded) {
			return run
		}
		var result strings.Builder
		for i := range len(decoded) {
			if strings.IndexByte(";/?:@&=+$,#%", decoded[i]) >= 0 {
				result.WriteString(run[3*i : 3*i+3])
			} else {
				result.WriteByte(decoded[i])
			}
		}
		return result.String()
	})
}

// DecodePathParameter decodes percent escapes in one path segment, keeping
// invalid UTF-8 runs as written.
func DecodePathParameter(raw string) string {
	if !strings.Contains(raw, "%") {
		return raw
	}
	return escapedBytes.ReplaceAllStringFunc(raw, func(run string) string {
		decoded, err := url.PathUnescape(run)
		if err != nil || !utf8.ValidString(decoded) {
			return run
		}
		return decoded
	})
}

// URLSearchParams decodes valid percent escapes even beside invalid ones.
func decodeFormValue(raw string) string {
	decoded := escapedBytes.ReplaceAllStringFunc(strings.ReplaceAll(raw, "+", " "), func(run string) string {
		v, _ := url.PathUnescape(run)
		return v
	})
	if utf8.ValidString(decoded) {
		return decoded
	}
	text, _ := unicode.UTF8.NewDecoder().String(decoded)
	return text
}

func firstQueryValue(query, key string) string {
	for pair := range strings.SplitSeq(query, "&") {
		name, value, _ := strings.Cut(pair, "=")
		if decodeFormValue(name) == key {
			return decodeFormValue(value)
		}
	}
	return ""
}

// Validate returns the parsed route input or a *zodx.RequestError for invalid input.
func Validate(r *http.Request, target string, schema zodx.Schema) (jsonx.Value, error) {
	var input jsonx.Value
	switch target {
	case "json":
		body, err := zodx.ReadJSONBody(r)
		if err != nil {
			if _, ok := err.(*zodx.RequestError); ok {
				return nil, err
			}
			return nil, &zodx.RequestError{Status: http.StatusBadRequest, Message: "Malformed JSON in request body"}
		}
		input = body
	case "query":
		input = zodx.QueryValues(r.URL.RawQuery)
	default:
		return nil, errors.New("unknown validation target: " + target)
	}
	value, err := zodx.Parse(r.Context(), schema, input)
	if invalid, ok := err.(*zodx.Error); ok {
		message := "Invalid input"
		if len(invalid.Issues) > 0 {
			message = invalid.FirstMessage()
		}
		return nil, &zodx.RequestError{Status: http.StatusBadRequest, Message: message}
	}
	return value, err
}
