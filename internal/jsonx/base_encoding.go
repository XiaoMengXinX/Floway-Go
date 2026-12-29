package jsonx

import (
	"encoding/base64"
	"encoding/hex"
	"strings"
	"unicode/utf8"
)

// The decoders below differ from encoding/base64 in what they tolerate; to
// encode, use base64.StdEncoding, base64.RawURLEncoding and encoding/hex.

// DecodeForgivingBase64 decodes standard Base64, ignoring ASCII white space and
// unused trailing bits. Padding may be omitted but not be wrong.
func DecodeForgivingBase64(text string) ([]byte, error) {
	return decodeForgiving(text, base64.StdEncoding)
}

// DecodeForgivingBase64URL is [DecodeForgivingBase64] for the URL alphabet.
func DecodeForgivingBase64URL(text string) ([]byte, error) {
	return decodeForgiving(text, base64.URLEncoding)
}

func decodeForgiving(text string, encoding *base64.Encoding) ([]byte, error) {
	if data, err := encoding.DecodeString(text); err == nil {
		return data, nil
	}
	compact := strings.Map(func(r rune) rune {
		switch r {
		case '\t', '\n', '\f', '\r', ' ':
			return -1
		}
		return r
	}, text)
	digits := strings.TrimRight(compact, "=")
	padding := len(compact) - len(digits)
	trailing := len(digits) % 4
	// Leave a lone final digit out so that a bad character elsewhere wins.
	complete := digits
	if trailing == 1 {
		complete = digits[:len(digits)-1] + "AA"
		if !isBase64Digit(encoding, digits[len(digits)-1]) {
			return nil, errBase64Character()
		}
	}
	data, err := encoding.WithPadding(base64.NoPadding).DecodeString(complete)
	switch {
	case err != nil:
		return nil, errBase64Character()
	case trailing == 1 && padding <= 2:
		return nil, SyntaxErrorf("The base64 input terminates with a single character, excluding padding (=).")
	case padding != 0 && (trailing < 2 || trailing+padding != 4):
		return nil, errBase64Character()
	}
	return data, nil
}

func isBase64Digit(encoding *base64.Encoding, c byte) bool {
	_, err := encoding.DecodeString(string([]byte{c, 'A', 'A', 'A'}))
	return err == nil
}

func errBase64Character() error {
	return SyntaxErrorf("Found a character that cannot be part of a valid base64 string.")
}

// DecodeCanonicalBase64 decodes text only if it is exactly the padded standard
// encoding of the result.
func DecodeCanonicalBase64(text string) (data []byte, ok bool) {
	return decodeCanonical(text, base64.StdEncoding)
}

// DecodeCanonicalBase64URL decodes text only if it is exactly the unpadded URL
// encoding of the result.
func DecodeCanonicalBase64URL(text string) (data []byte, ok bool) {
	return decodeCanonical(text, base64.RawURLEncoding)
}

func decodeCanonical(text string, encoding *base64.Encoding) ([]byte, bool) {
	// encoding/base64 skips line breaks even in strict mode.
	if strings.ContainsAny(text, "\r\n") {
		return nil, false
	}
	data, err := encoding.Strict().DecodeString(text)
	if err != nil {
		return nil, false
	}
	return data, true
}

// DecodeHex decodes hex of either case.
func DecodeHex(text string) ([]byte, error) {
	data, err := hex.DecodeString(text)
	if err != nil {
		return nil, SyntaxErrorf("Input string must contain hex characters in even length")
	}
	return data, nil
}

// DecodeUTF8 converts bytes to text, keeping a leading U+FEFF. Invalid input is
// a TypeError, as with JavaScript's fatal TextDecoder.
func DecodeUTF8(data []byte) (string, error) {
	if !utf8.Valid(data) {
		return "", errInvalidUTF8()
	}
	return string(data), nil
}

func errInvalidUTF8() error {
	return &TypeError{Message: "The encoded data was not valid for encoding utf-8", Code: "ERR_ENCODING_INVALID_ENCODED_DATA"}
}
