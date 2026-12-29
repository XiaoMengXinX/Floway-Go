package common

import (
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Base64Image is the content of a Base64 image data URL.
type Base64Image struct {
	MimeType string // lower-case type/subtype
	Base64   string // the payload, not validated
}

// ParseBase64ImageDataURL splits an image data URL whose last parameter is
// ";base64".
func ParseBase64ImageDataURL(url string) (Base64Image, bool) {
	header, payload, ok := strings.Cut(url, ",")
	if !ok {
		return Base64Image{}, false
	}
	const scheme, marker = "data:", ";base64"
	if len(header) < len(scheme)+len(marker) {
		return Base64Image{}, false
	}
	end := len(header) - len(marker)
	// ToLower rather than EqualFold, which would accept U+017F for "s".
	if strings.ToLower(header[:len(scheme)]) != scheme || strings.ToLower(header[end:]) != marker {
		return Base64Image{}, false
	}
	parsed, _ := ParseMediaType(header[len(scheme):end])
	if parsed.Type != "image" {
		return Base64Image{}, false
	}
	return Base64Image{MimeType: parsed.Essence, Base64: payload}, true
}

// IsBase64ImageDataURL reports whether a value is a Base64 image data URL.
// It reads no blobs, so the header of a LazyText must be inline.
func IsBase64ImageDataURL(url jsonx.Value) (bool, error) {
	if text, ok := url.(string); ok {
		_, ok := ParseBase64ImageDataURL(text)
		return ok, nil
	}
	prefix, ok, err := jsonx.MatchInlineDataURLPrefix(url)
	if err != nil {
		return false, err
	}
	return ok && IsImageMediaType(prefix.MimeType), nil
}
