package shared

import (
	"slices"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Ids of the ways to reach an upstream without a proxy.
const (
	DirectFetchID   = "direct_fetch"
	DirectConnectID = "direct_connect"
)

// DirectFallbackIDs lists the ids that do not name a proxy.
var DirectFallbackIDs = []string{DirectFetchID, DirectConnectID}

// IsDirectFallbackID reports whether id is one of [DirectFallbackIDs].
func IsDirectFallbackID(id string) bool { return slices.Contains(DirectFallbackIDs, id) }

// ProxyFallbackEntry is a way to reach an upstream: a proxy or direct.
type ProxyFallbackEntry struct {
	ID    string
	Colos []string // the locations for which the entry is meant; nil for all
}

// Object returns the JSON form.
func (e ProxyFallbackEntry) Object() *jsonx.Object {
	object := jsonx.NewObject(jsonx.M("id", e.ID))
	if e.Colos != nil {
		object.Set("colos", toArray(e.Colos))
	}
	return object
}

// NormalizeProxyFallbackList cleans up ids and locations. Of entries with the
// same id, the first is kept.
func NormalizeProxyFallbackList(entries []ProxyFallbackEntry) []ProxyFallbackEntry {
	normalized := make([]ProxyFallbackEntry, 0, len(entries))
	for _, entry := range entries {
		id := jsonx.Trim(entry.ID)
		if id == "" || slices.ContainsFunc(normalized, func(e ProxyFallbackEntry) bool { return e.ID == id }) {
			continue
		}
		normalized = append(normalized, ProxyFallbackEntry{id, normalizeColos(entry.Colos)})
	}
	return normalized
}

// ParseProxyFallbackList validates a stored or decoded JSON value as JavaScript's
// normalizeProxyFallbackList does and cleans it up.
func ParseProxyFallbackList(value jsonx.Value) ([]ProxyFallbackEntry, error) {
	var values []jsonx.Value
	switch value := value.(type) {
	case *jsonx.Array:
		values = value.Items()
	case string:
		if value != "" {
			return nil, jsonx.TypeErrorf("Cannot read properties of undefined (reading 'trim')")
		}
	default:
		return nil, jsonx.TypeErrorf("entries is not iterable")
	}
	normalized := make([]ProxyFallbackEntry, 0, len(values))
	seen := map[string]bool{}
	for _, raw := range values {
		object, ok := raw.(*jsonx.Object)
		if !ok {
			switch raw {
			case nil:
				return nil, jsonx.TypeErrorf("Cannot read properties of null (reading 'id')")
			case jsonx.Undefined:
				return nil, jsonx.TypeErrorf("Cannot read properties of undefined (reading 'id')")
			}
			return nil, jsonx.TypeErrorf("Cannot read properties of undefined (reading 'trim')")
		}
		var id string
		field := object.Field("id")
		switch {
		case field == nil:
			return nil, jsonx.TypeErrorf("Cannot read properties of null (reading 'trim')")
		case field == jsonx.Undefined:
			return nil, jsonx.TypeErrorf("Cannot read properties of undefined (reading 'trim')")
		default:
			text, ok := field.(string)
			if !ok {
				return nil, jsonx.TypeErrorf("raw.id.trim is not a function")
			}
			id = jsonx.Trim(text)
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		colos, err := parseProxyFallbackColos(object.Field("colos"))
		if err != nil {
			return nil, err
		}
		normalized = append(normalized, ProxyFallbackEntry{ID: id, Colos: colos})
	}
	return normalized, nil
}

func parseProxyFallbackColos(value jsonx.Value) ([]string, error) {
	if value == jsonx.Undefined {
		return nil, nil
	}
	var values []jsonx.Value
	switch value := value.(type) {
	case *jsonx.Array:
		values = value.Items()
	case string:
		for _, part := range codePoints(value) {
			values = append(values, part)
		}
	default:
		return nil, jsonx.TypeErrorf("colos is not iterable")
	}
	colos := make([]string, 0, len(values))
	for _, raw := range values {
		text, ok := raw.(string)
		if !ok {
			switch raw {
			case nil:
				return nil, jsonx.TypeErrorf("Cannot read properties of null (reading 'trim')")
			case jsonx.Undefined:
				return nil, jsonx.TypeErrorf("Cannot read properties of undefined (reading 'trim')")
			}
			return nil, jsonx.TypeErrorf("raw.trim is not a function")
		}
		colos = append(colos, text)
	}
	return normalizeColos(colos), nil
}

func normalizeColos(colos []string) []string {
	upper := make([]string, len(colos))
	for i, colo := range colos {
		upper[i] = toUpper(jsonx.Trim(colo))
	}
	if upper = unique(upper); len(upper) == 0 {
		return nil
	}
	return upper
}

// unicode18Upper has the case mappings that x/text, at Unicode 17, lacks.
var unicode18Upper = func() *strings.Replacer {
	pairs := []string{"\u0277", "\uA7DD", "\u027C", "\uA7E2", "\uAB4B", "\uAB6C", "\uAB4C", "\uAB6D", "\U0001DF95", "SS"}
	for _, lower := range []rune{
		0x1DF41, 0x1DF49, 0x1DF4B, 0x1DF4E, 0x1DF52, 0x1DF69, 0x1DF6B, 0x1DF6D, 0x1DF6F, 0x1DF73, 0x1DF75, 0x1DF77,
		0x1DF79, 0x1DF7B, 0x1DF7D, 0x1DF7F,
	} {
		pairs = append(pairs, string(lower), string(lower-1))
	}
	return strings.NewReplacer(pairs...)
}()

// toUpper is JavaScript's toUpperCase.
func toUpper(text string) string {
	return unicode18Upper.Replace(cases.Upper(language.Und).String(text))
}
