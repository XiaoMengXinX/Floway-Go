package pipeline

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Header is one header field whose value may be secret. The bytes of the value
// are those on the wire, so text outside ASCII is Latin-1, not UTF-8. A secret
// value prints and marshals as [REDACTED].
type Header struct {
	Name   string
	value  string
	secret Secret[string]
	hidden bool // the value is in secret
}

// Plain returns a header with a value that may be shown.
func Plain(name, value string) Header { return Header{Name: name, value: value} }

// Hidden returns a header with a secret value.
func Hidden(name string, value Secret[string]) Header {
	return Header{Name: name, secret: value, hidden: true}
}

func (h Header) IsSecret() bool { return h.hidden }

// Value returns a plain value and fails for a secret one.
func (h Header) Value() (string, error) {
	if h.IsSecret() {
		return "", &TypeError{fmt.Sprintf(`Header "%s" holds a Secret value and cannot be read as plain text`, h.Name)}
	}
	return h.value, nil
}

// Reveal returns the value even if it is secret.
func (h Header) Reveal() string {
	if h.IsSecret() {
		return h.secret.Reveal()
	}
	return h.value
}

// shown returns the value as text that may be displayed.
func (h Header) shown() string {
	if h.IsSecret() {
		return redacted
	}
	runes := make([]rune, len(h.value))
	for i := range len(h.value) {
		runes[i] = rune(h.value[i])
	}
	return string(runes)
}

func (h Header) String() string { return h.Name + ": " + h.shown() }

// Format covers every verb, including %#v and %x.
func (h Header) Format(f fmt.State, _ rune) { io.WriteString(f, h.String()) }

// MarshalJSON writes a [name, value] pair.
func (h Header) MarshalJSON() ([]byte, error) { return json.Marshal([2]string{h.Name, h.shown()}) }

func (h Header) LogValue() slog.Value { return slog.StringValue(h.String()) }

func (h Header) named(name string) bool {
	return jsonx.LowerCase(h.Name) == jsonx.LowerCase(name)
}

// Headers is an ordered header list. Names keep their case but compare without
// it. Methods never modify the receiver.
type Headers []Header

// HeadersFromHTTP lists h the way a Web Headers object enumerates: lower-case
// names in order, repeated values joined with ", " ("; " for Cookie), and
// then every Set-Cookie separately. Keys of h that differ only in case count
// as one name whose values come in the order of the keys.
func HeadersFromHTTP(h http.Header) Headers {
	values := map[string][]string{}
	for _, key := range slices.Sorted(maps.Keys(h)) {
		name := strings.ToLower(key)
		for _, item := range h[key] {
			values[name] = append(values[name], strings.Trim(item, "\t\n\r "))
		}
	}
	names := make([]string, 0, len(values))
	for name := range values {
		if name != "set-cookie" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	headers := make(Headers, 0, len(names)+len(values["set-cookie"]))
	for _, name := range names {
		separator := ", "
		if name == "cookie" {
			separator = "; "
		}
		headers = append(headers, Plain(name, strings.Join(values[name], separator)))
	}
	for _, cookie := range values["set-cookie"] {
		headers = append(headers, Plain("set-cookie", cookie))
	}
	return headers
}

// Get returns the first value under name. It fails if that value is secret.
func (hs Headers) Get(name string) (value string, ok bool, err error) {
	for _, h := range hs {
		if h.named(name) {
			value, err = h.Value()
			return value, err == nil, err
		}
	}
	return "", false, nil
}

// GetAll returns every value under name. It fails if any is secret.
func (hs Headers) GetAll(name string) ([]string, error) {
	values := []string{}
	for _, h := range hs {
		if h.named(name) {
			value, err := h.Value()
			if err != nil {
				return nil, err
			}
			values = append(values, value)
		}
	}
	return values, nil
}

// Has reports whether name is present, secret or not.
func (hs Headers) Has(name string) bool {
	return slices.ContainsFunc(hs, func(h Header) bool { return h.named(name) })
}

// With returns a copy in which header takes the place of the first field of its
// name and any others of that name are gone. A new name is added at the end.
func (hs Headers) With(header Header) Headers {
	result := make(Headers, 0, len(hs)+1)
	placed := false
	for _, h := range hs {
		switch {
		case !h.named(header.Name):
			result = append(result, h)
		case !placed:
			result = append(result, header)
			placed = true
		}
	}
	if !placed {
		result = append(result, header)
	}
	return result
}

// Without returns a copy that lacks every field called name.
func (hs Headers) Without(name string) Headers {
	return hs.Filter(func(h Header) bool { return !h.named(name) })
}

// Filter returns a copy with the fields for which keep is true.
func (hs Headers) Filter(keep func(Header) bool) Headers {
	result := make(Headers, 0, len(hs))
	for _, h := range hs {
		if keep(h) {
			result = append(result, h)
		}
	}
	return result
}

// PlainEntries returns all names and values. It fails if any value is secret.
func (hs Headers) PlainEntries() ([][2]string, error) {
	entries := make([][2]string, 0, len(hs))
	for _, h := range hs {
		value, err := h.Value()
		if err != nil {
			return nil, err
		}
		entries = append(entries, [2]string{h.Name, value})
	}
	return entries, nil
}
