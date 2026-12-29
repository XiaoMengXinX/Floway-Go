package shared

import (
	"encoding/base64"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const base64Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"

var whitespaceRemover = strings.NewReplacer("\t", "", "\n", "", "\f", "", "\r", "", " ", "")

// UTF8Bytes encodes text, with U+FFFD in place of every lone surrogate.
func UTF8Bytes(text string) []byte { return []byte(jsonx.ToWellFormed(text)) }

// DecodeUTF8Lossy converts bytes to text, replacing each maximal prefix of an
// invalid sequence with one U+FFFD.
func DecodeUTF8Lossy(data []byte) string {
	var text strings.Builder
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		if r == utf8.RuneError && size == 1 {
			for size < len(data) && !utf8.FullRune(data[:size]) {
				size++
			}
			// The last byte added made the sequence invalid; it starts anew.
			if size > 1 && utf8.FullRune(data[:size]) {
				size--
			}
		}
		text.WriteRune(r)
		data = data[size:]
	}
	return text.String()
}

// EncodeBase64URL encodes data without padding.
func EncodeBase64URL(data []byte) string { return base64.RawURLEncoding.EncodeToString(data) }

// DecodeBase64 decodes the standard alphabet with the tolerance of the
// "forgiving-base64 decode" algorithm: white space, missing padding and stray
// trailing bits are accepted.
func DecodeBase64(text string) ([]byte, error) {
	digits, err := normalizeForgivingBase64(text)
	if err != nil {
		return nil, err
	}
	return base64.RawStdEncoding.DecodeString(digits)
}

// DecodeBase64URL is [DecodeBase64] for text that may use either alphabet.
func DecodeBase64URL(text string) ([]byte, error) {
	return DecodeBase64(strings.NewReplacer("-", "+", "_", "/").Replace(text))
}

// normalizeForgivingBase64 returns the canonical digits of text without padding.
func normalizeForgivingBase64(text string) (string, error) {
	digits := whitespaceRemover.Replace(text)
	if jsonx.UTF16Len(digits)%4 == 0 {
		if stripped, ok := strings.CutSuffix(digits, "=="); ok {
			digits = stripped
		} else {
			digits = strings.TrimSuffix(digits, "=")
		}
	}
	length := jsonx.UTF16Len(digits)
	if length%4 == 1 {
		return "", errors.New("Invalid base64 length")
	}
	if strings.Trim(digits, base64Alphabet) != "" {
		return "", errors.New("Invalid base64 character")
	}
	unusedBits := 0
	switch length % 4 {
	case 0:
		return digits, nil
	case 2:
		unusedBits = 4
	case 3:
		unusedBits = 2
	}
	last := strings.IndexByte(base64Alphabet, digits[length-1])
	return digits[:length-1] + base64Alphabet[last>>unusedBits<<unusedBits:][:1], nil
}
