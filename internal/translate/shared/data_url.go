package shared

import (
	"encoding/base64"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

const base64Marker = ";base64"

// DataURL is the content of a data URL.
type DataURL struct {
	MediaType string      // as written, or "" if the URL states none
	Data      jsonx.Value // Base64 text, a string or LazyText
}

// leadingInlineText returns as much of the start of a text value as is known
// without reading a blob.
func leadingInlineText(value jsonx.Value) string {
	switch value := value.(type) {
	case string:
		return value
	case jsonx.LazyText:
		return value.Chunks()[0].Text
	}
	return ""
}

// IsDataURL reports whether a text value starts with "data:" in any case.
func IsDataURL(value jsonx.Value) bool {
	_, ok := cutDataScheme(leadingInlineText(value))
	return ok
}

func cutDataScheme(url string) (rest string, ok bool) {
	const scheme = "data:"
	if len(url) < len(scheme) || strings.ToLower(url[:len(scheme)]) != scheme {
		return "", false
	}
	return url[len(scheme):], true
}

// URLScheme returns the lower-case scheme of a text value, or "" if it has
// none.
func URLScheme(value jsonx.Value) string {
	scheme, _, ok := strings.Cut(leadingInlineText(value), ":")
	if !ok {
		return ""
	}
	return LowerCase(scheme)
}

// LowerCase is String.prototype.toLowerCase, which keeps lone surrogates.
func LowerCase(text string) string {
	return jsonx.LowerCase(text)
}

// ToBase64DataURL returns a data URL for Base64 text, which may be LazyText.
func ToBase64DataURL(mediaType, data jsonx.Value) (jsonx.Value, error) {
	mime, err := common.ToString(mediaType)
	if err != nil {
		return nil, err
	}
	prefix := "data:" + mime + ";base64,"
	if jsonx.IsLazyText(data) {
		return jsonx.ConcatText(prefix, data), nil
	}
	text, err := common.ToString(data)
	if err != nil {
		return nil, err
	}
	return prefix + text, nil
}

// ParseDataURL decodes a data URL. That of a LazyText must be such that no blob
// has to be read; see [DataURLNeedsUnspill].
func ParseDataURL(url jsonx.Value) (DataURL, error) {
	if lazy, ok := url.(jsonx.LazyText); ok {
		parsed, ok := parseLazyDataURL(lazy)
		if !ok {
			return DataURL{}, NewInputError("Lazy data URL requires unspilling before parsing.")
		}
		return parsed, nil
	}
	text, err := common.ToString(url)
	if err != nil {
		return DataURL{}, err
	}
	rest, isData := cutDataScheme(text)
	header, body, hasBody := strings.Cut(rest, ",")
	if !isData || !hasBody {
		shown, err := sliceForMessage(url, 32)
		if err != nil {
			return DataURL{}, err
		}
		return DataURL{}, NewInputError("Expected a data URL, got '" + shown + "'.")
	}
	mediaType, isBase64 := parseDataHeader(header)
	switch {
	case !isBase64:
		body = base64.StdEncoding.EncodeToString(decodePercent(body))
	case strings.Contains(body, "%"):
		body = latin1(decodePercent(body))
	}
	return DataURL{mediaType, body}, nil
}

// sliceForMessage is String.prototype.slice as the text of an error message
// uses it, keeping the value as it is rather than coercing it first.
func sliceForMessage(value jsonx.Value, end int) (string, error) {
	switch value := value.(type) {
	case string:
		return jsonx.Slice(value, 0, end), nil
	case *jsonx.Array:
		return common.ToString(jsonx.NewArray(value.Items()[:min(end, value.Len())]...))
	default:
		if _, err := common.ReadableObject(value, "slice"); err != nil {
			return "", err
		}
		return "", jsonx.TypeErrorf("url.slice is not a function")
	}
}

// parseDataHeader splits what is between "data:" and the comma.
func parseDataHeader(header string) (mediaType string, isBase64 bool) {
	if at := len(header) - len(base64Marker); at >= 0 && strings.ToLower(header[at:]) == base64Marker {
		header, isBase64 = header[:at], true
	}
	if strings.HasPrefix(header, ";") {
		header = "text/plain" + header
	}
	return header, isBase64
}

// decodePercent replaces percent escapes by their bytes and encodes the rest as
// UTF-8.
func decodePercent(text string) []byte {
	text = jsonx.ToWellFormed(text)
	data := make([]byte, 0, len(text))
	for i := 0; i < len(text); i++ {
		if text[i] == '%' && i+2 < len(text) {
			if value, err := strconv.ParseUint(text[i+1:i+3], 16, 8); err == nil {
				data = append(data, byte(value))
				i += 2
				continue
			}
		}
		data = append(data, text[i])
	}
	return data
}

// latin1 returns a string with one character per byte.
func latin1(data []byte) string {
	runes := make([]rune, len(data))
	for i, b := range data {
		runes[i] = rune(b)
	}
	return string(runes)
}

// parseLazyDataURL parses a Base64 data URL whose header is inline and whose
// remainder is Base64 as it stands.
func parseLazyDataURL(url jsonx.LazyText) (parsed DataURL, ok bool) {
	chunks := url.Chunks()
	header, body, hasBody := strings.Cut(chunks[0].Text, ",")
	header, isData := cutDataScheme(header)
	if !hasBody || !isData {
		return DataURL{}, false
	}
	mediaType, isBase64 := parseDataHeader(header)
	if !isBase64 {
		return DataURL{}, false
	}
	rest := append([]jsonx.LazyChunk{jsonx.InlineChunk(body)}, chunks[1:]...)
	for _, chunk := range rest {
		if chunk.Blob != nil && chunk.Blob.Encoding != jsonx.BlobBase64Binary || strings.Contains(chunk.Text, "%") {
			return DataURL{}, false
		}
	}
	return DataURL{mediaType, jsonx.NewText(rest...)}, true
}

// DataURLNeedsUnspill reports whether value is a LazyText holding a data URL
// that [ParseDataURL] cannot parse.
func DataURLNeedsUnspill(value jsonx.Value) bool {
	lazy, ok := value.(jsonx.LazyText)
	if !ok || !IsDataURL(value) {
		return false
	}
	_, ok = parseLazyDataURL(lazy)
	return !ok
}
