package common

import "strings"

// MediaType is a parsed media type without parameters, in lower case.
type MediaType struct {
	Essence string // Type + "/" + Subtype
	Type    string
	Subtype string
}

// ParseMediaType parses a Content-Type value. Parameters are ignored, even
// malformed ones. An empty value is not a media type.
func ParseMediaType(value string) (MediaType, bool) {
	value, _, _ = strings.Cut(strings.TrimLeft(value, " \t"), ";")
	// U+212A is the only non-ASCII character that JavaScript lowers to ASCII.
	// Lowering the rest with Go's rules would also turn U+0130 into "i".
	value = strings.ReplaceAll(strings.TrimRight(value, " \t"), "\u212A", "k")
	if strings.ContainsFunc(value, func(r rune) bool { return r != '/' && !isTokenChar(r) }) {
		return MediaType{}, false
	}
	essence := strings.ToLower(value)
	mainType, subtype, _ := strings.Cut(essence, "/")
	if mainType == "" || subtype == "" || strings.Contains(subtype, "/") {
		return MediaType{}, false
	}
	return MediaType{Essence: essence, Type: mainType, Subtype: subtype}, true
}

func isTokenChar(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
		strings.ContainsRune("!#$%&'*+-.^_`|~", r)
}

// MediaTypeEssence returns the lower-case type/subtype of a Content-Type value,
// or "" if it is malformed.
func MediaTypeEssence(value string) string {
	parsed, _ := ParseMediaType(value)
	return parsed.Essence
}

func (m MediaType) hasSuffix(suffix string) bool {
	name, ok := strings.CutSuffix(m.Subtype, "+"+suffix)
	return ok && name != ""
}

func (m MediaType) isJSON() bool { return m.Essence == "application/json" || m.hasSuffix("json") }

func (m MediaType) isXML() bool {
	return m.Essence == "application/xml" || m.Essence == "text/xml" || m.hasSuffix("xml")
}

// IsJSONMediaType reports whether value is application/json or ends in +json.
func IsJSONMediaType(value string) bool {
	parsed, _ := ParseMediaType(value)
	return parsed.isJSON()
}

// IsXMLMediaType reports whether value is an XML type or ends in +xml.
func IsXMLMediaType(value string) bool {
	parsed, _ := ParseMediaType(value)
	return parsed.isXML()
}

// IsTextualMediaType reports whether content of this type can be shown as text.
func IsTextualMediaType(value string) bool {
	parsed, _ := ParseMediaType(value)
	return parsed.Type == "text" || parsed.isJSON() || parsed.isXML() ||
		parsed.Essence == "application/javascript" || parsed.Essence == "application/x-www-form-urlencoded"
}

// IsEventStreamMediaType reports whether value is text/event-stream.
func IsEventStreamMediaType(value string) bool {
	return MediaTypeEssence(value) == "text/event-stream"
}

// IsImageMediaType reports whether value is an image type.
func IsImageMediaType(value string) bool {
	parsed, _ := ParseMediaType(value)
	return parsed.Type == "image"
}

// IsMultipartFormDataMediaType reports whether value is multipart/form-data.
func IsMultipartFormDataMediaType(value string) bool {
	return MediaTypeEssence(value) == "multipart/form-data"
}
