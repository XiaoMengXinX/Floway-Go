package shared

import (
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// malformedComponentError is JavaScript's URIError.
type malformedComponentError struct{}

func (malformedComponentError) Error() string     { return "URI malformed" }
func (malformedComponentError) ErrorName() string { return "URIError" }

// decodeComponent is JavaScript's decodeURIComponent.
func decodeComponent(text string) (string, error) {
	decoded, err := url.PathUnescape(text)
	if err != nil || !utf8.ValidString(decoded) {
		return "", malformedComponentError{}
	}
	return decoded, nil
}

// encodeComponent is JavaScript's encodeURIComponent.
func encodeComponent(text string) (string, error) {
	if !utf8.ValidString(text) {
		return "", malformedComponentError{}
	}
	return percentEncode(text, "-_.!~*'()"), nil
}

// encodeForm encodes text for an application/x-www-form-urlencoded query.
func encodeForm(text string) string {
	return strings.ReplaceAll(percentEncode(jsonx.ToWellFormed(text), "*-._ "), " ", "+")
}

func percentEncode(text, unescapedMarks string) string {
	const hexDigits = "0123456789ABCDEF"
	var encoded strings.Builder
	for _, c := range []byte(text) {
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', strings.IndexByte(unescapedMarks, c) >= 0:
			encoded.WriteByte(c)
		default:
			encoded.Write([]byte{'%', hexDigits[c>>4], hexDigits[c&15]})
		}
	}
	return encoded.String()
}

// query holds the parameters of a URL as URLSearchParams decodes them.
type query map[string]string

// parseQuery decodes search, which may start with a question mark. The first of
// several values of a parameter counts.
func parseQuery(search string) query {
	params := query{}
	for pair := range strings.SplitSeq(strings.TrimPrefix(search, "?"), "&") {
		if pair == "" {
			continue
		}
		name, value, _ := strings.Cut(pair, "=")
		name = decodeForm(name)
		if _, repeated := params[name]; !repeated {
			params[name] = decodeForm(value)
		}
	}
	return params
}

func decodeForm(text string) string {
	var decoded []byte
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c == '+' {
			c = ' '
		} else if c == '%' && i+2 < len(text) {
			if raw, err := jsonx.DecodeHex(text[i+1 : i+3]); err == nil {
				c = raw[0]
				i += 2
			}
		}
		decoded = append(decoded, c)
	}
	return DecodeUTF8Lossy(decoded)
}

// SetQueryParam applies URLSearchParams.set to a raw query, preserving pair order.
func SetQueryParam(query, name, value string) string {
	var pairs []string
	found := false
	for pair := range strings.SplitSeq(jsonx.ToWellFormed(query), "&") {
		if pair == "" {
			continue
		}
		k, v, _ := strings.Cut(pair, "=")
		key := decodeForm(k)
		if key == name {
			if found {
				continue
			}
			found = true
			pairs = append(pairs, encodeForm(name)+"="+encodeForm(value))
		} else {
			pairs = append(pairs, encodeForm(key)+"="+encodeForm(decodeForm(v)))
		}
	}
	if !found {
		pairs = append(pairs, encodeForm(name)+"="+encodeForm(value))
	}
	return strings.Join(pairs, "&")
}
