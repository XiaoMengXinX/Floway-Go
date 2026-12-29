package httpx

import (
	"bytes"
	"errors"
	"io"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

type mimeParameter struct{ name, value string }

type parsedMIMEType struct {
	essence string
	params  []mimeParameter
}

// DataURLResponse returns the response a data: URL describes.
func DataURLResponse(target *weburl.URL) (*Response, error) {
	raw, _, _ := strings.Cut(target.String(), "#")
	contentType, body, ok := parseDataURL(strings.TrimPrefix(raw, "data:"))
	if !ok {
		return nil, &FetchError{Message: "fetch failed", Cause: errors.New("failed to fetch the data URL")}
	}
	headers := NewHeaders([]HeaderLine{{Name: "content-type", Value: contentType}})
	return &Response{
		Status:     200,
		StatusText: "OK",
		Headers:    headers,
		Body:       io.NopCloser(bytes.NewReader(body)),
		URL:        raw,
	}, nil
}

func parseDataURL(input string) (string, []byte, bool) {
	comma := strings.IndexByte(input, ',')
	if comma < 0 {
		return "", nil, false
	}
	rawMime := input[:comma]
	encodedBody := input[comma+1:]
	mimeType := trimASCIIWhitespace(rawMime)
	body := percentDecodeBytes([]byte(encodedBody))
	if isBase64MIMEType(mimeType) {
		text := latin1String(body)
		decoded, err := jsonx.DecodeForgivingBase64(text)
		if err != nil {
			return "", nil, false
		}
		body = decoded
		mimeType = strings.TrimRight(mimeType[:len(mimeType)-6], " ")
		mimeType = mimeType[:len(mimeType)-1]
	}
	if strings.HasPrefix(mimeType, ";") {
		mimeType = "text/plain" + mimeType
	}
	parsed, ok := parseMIMEType(mimeType)
	if !ok {
		parsed, _ = parseMIMEType("text/plain;charset=US-ASCII")
	}
	return serializeMIMEType(parsed), body, true
}

func isBase64MIMEType(mimeType string) bool {
	if len(mimeType) < 7 || !strings.EqualFold(mimeType[len(mimeType)-6:], "base64") {
		return false
	}
	i := len(mimeType) - 6
	for i > 0 && mimeType[i-1] == ' ' {
		i--
	}
	return i > 0 && mimeType[i-1] == ';'
}

func latin1String(data []byte) string {
	var b strings.Builder
	b.Grow(len(data))
	for _, c := range data {
		b.WriteRune(rune(c))
	}
	return b.String()
}

func trimASCIIWhitespace(s string) string {
	return strings.Trim(s, "\t\n\f\r ")
}

func percentDecodeBytes(input []byte) []byte {
	output := make([]byte, 0, len(input))
	for i := 0; i < len(input); i++ {
		if input[i] == '%' && i+2 < len(input) && isHexByte(input[i+1]) && isHexByte(input[i+2]) {
			output = append(output, hexByte(input[i+1])<<4|hexByte(input[i+2]))
			i += 2
		} else {
			output = append(output, input[i])
		}
	}
	return output
}

func isHexByte(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'A' && b <= 'F' || b >= 'a' && b <= 'f'
}

func hexByte(b byte) byte {
	if b >= '0' && b <= '9' {
		return b - '0'
	}
	return (b & 0xDF) - 'A' + 10
}

func isHTTPToken(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.IndexByte("-!#$%&'*+.^_`|~", c) >= 0) {
			return false
		}
	}
	return true
}

func trimHTTPWhitespace(s string) string {
	return strings.Trim(s, "\r\n\t ")
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func isQuotedStringToken(s string) bool {
	for i := range len(s) {
		c := s[i]
		if c == '\t' || c >= 0x20 && c <= 0x7e || c >= 0x80 {
			continue
		}
		return false
	}
	return true
}

func parseMIMEType(input string) (parsedMIMEType, bool) {
	input = trimHTTPWhitespace(input)
	slash := strings.IndexByte(input, '/')
	if slash <= 0 {
		return parsedMIMEType{}, false
	}
	typ := input[:slash]
	if !isHTTPToken(typ) {
		return parsedMIMEType{}, false
	}
	rest := input[slash+1:]
	semi := strings.IndexByte(rest, ';')
	subtype := rest
	if semi >= 0 {
		subtype, rest = rest[:semi], rest[semi:]
	} else {
		rest = ""
	}
	subtype = strings.TrimRight(subtype, "\r\n\t ")
	if !isHTTPToken(subtype) {
		return parsedMIMEType{}, false
	}
	result := parsedMIMEType{essence: asciiLower(typ) + "/" + asciiLower(subtype)}
	has := func(name string) bool {
		for _, p := range result.params {
			if p.name == name {
				return true
			}
		}
		return false
	}
	for rest != "" {
		// rest starts with ';'
		rest = rest[1:]
		rest = strings.TrimLeft(rest, "\r\n\t ")
		end := strings.IndexAny(rest, ";=")
		var name string
		if end < 0 {
			name, rest = rest, ""
		} else {
			name, rest = rest[:end], rest[end:]
		}
		name = asciiLower(name)
		if rest != "" {
			if rest[0] == ';' {
				continue
			}
			rest = rest[1:]
		}
		if rest == "" {
			break
		}
		var value string
		if rest[0] == '"' {
			value, rest = collectHTTPQuotedString(rest)
			if semi := strings.IndexByte(rest, ';'); semi >= 0 {
				rest = rest[semi:]
			} else {
				rest = ""
			}
		} else {
			if semi := strings.IndexByte(rest, ';'); semi >= 0 {
				value, rest = rest[:semi], rest[semi:]
			} else {
				value, rest = rest, ""
			}
			value = strings.TrimRight(value, "\r\n\t ")
			if value == "" {
				continue
			}
		}
		if name != "" && isHTTPToken(name) && (value == "" || isQuotedStringToken(value)) && !has(name) {
			result.params = append(result.params, mimeParameter{name, value})
		}
	}
	return result, true
}

func collectHTTPQuotedString(input string) (string, string) {
	// input starts with '"'
	input = input[1:]
	var b strings.Builder
	for len(input) > 0 {
		if input[0] == '"' {
			return b.String(), input[1:]
		}
		if input[0] == '\\' {
			if len(input) == 1 {
				b.WriteByte('\\')
				return b.String(), ""
			}
			b.WriteByte(input[1])
			input = input[2:]
			continue
		}
		b.WriteByte(input[0])
		input = input[1:]
	}
	return b.String(), ""
}

func serializeMIMEType(m parsedMIMEType) string {
	var b strings.Builder
	b.WriteString(m.essence)
	for _, p := range m.params {
		b.WriteByte(';')
		b.WriteString(p.name)
		b.WriteByte('=')
		value := p.value
		if !isHTTPToken(value) {
			value = strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value)
			value = `"` + value + `"`
		}
		b.WriteString(value)
	}
	return b.String()
}
