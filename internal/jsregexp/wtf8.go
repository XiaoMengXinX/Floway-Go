package jsregexp

import (
	"unicode/utf16"
	"unicode/utf8"
)

const (
	surrogateMin = 0xD800
	trailMin     = 0xDC00
	surrogateMax = 0xDFFF
)

func isLead(c rune) bool  { return surrogateMin <= c && c < trailMin }
func isTrail(c rune) bool { return trailMin <= c && c <= surrogateMax }

// appendUTF16 appends c, which may be a lone surrogate.
func appendUTF16(units []uint16, c rune) []uint16 {
	if surrogateMin <= c && c <= surrogateMax {
		return append(units, uint16(c))
	}
	return utf16.AppendRune(units, c)
}

// decodeUTF16 converts UTF-8 with WTF-8 encoded lone surrogates to UTF-16.
// Every other invalid byte becomes U+FFFD.
func decodeUTF16(s string) []uint16 {
	units := make([]uint16, 0, len(s))
	for i := 0; i < len(s); {
		if s[i] == 0xED && i+2 < len(s) && s[i+1]&0xE0 == 0xA0 && s[i+2]&0xC0 == 0x80 {
			units = append(units, 0xD000|uint16(s[i+1]&0x3F)<<6|uint16(s[i+2]&0x3F))
			i += 3
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		units = utf16.AppendRune(units, r)
		i += size
	}
	return units
}

// encodeWTF8 is the inverse of decodeUTF16.
func encodeWTF8(units []uint16) string {
	b := make([]byte, 0, len(units))
	for i := 0; i < len(units); i++ {
		c := rune(units[i])
		switch {
		case isLead(c) && i+1 < len(units) && isTrail(rune(units[i+1])):
			b = utf8.AppendRune(b, utf16.DecodeRune(c, rune(units[i+1])))
			i++
		case surrogateMin <= c && c <= surrogateMax:
			b = append(b, 0xED, 0x80|byte(c>>6&0x3F), 0x80|byte(c&0x3F))
		default:
			b = utf8.AppendRune(b, c)
		}
	}
	return string(b)
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}
