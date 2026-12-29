package jsonx

import (
	"cmp"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	highSurrogateMin = 0xD800
	lowSurrogateMin  = 0xDC00
	surrogateMax     = 0xDFFF
)

func isHighSurrogate(r rune) bool { return r >= highSurrogateMin && r < lowSurrogateMin }
func isLowSurrogate(r rune) bool  { return r >= lowSurrogateMin && r <= surrogateMax }

// surrogateAt reports whether the three bytes of a surrogate start at s[i].
func surrogateAt[T []byte | string](s T, i int) bool {
	return len(s)-i >= 3 && s[i] == 0xED && s[i+1]&0xE0 == 0xA0 && s[i+2]&0xC0 == 0x80
}

// decodeRune is utf8.DecodeRuneInString extended to lone surrogates.
func decodeRune(s string) (rune, int) {
	if surrogateAt(s, 0) {
		return 0xD000 | rune(s[1]&0x3F)<<6 | rune(s[2]&0x3F), 3
	}
	return utf8.DecodeRuneInString(s)
}

func appendSurrogate(dst []byte, r rune) []byte {
	return append(dst, 0xED, 0x80|byte(r>>6)&0x3F, 0x80|byte(r)&0x3F)
}

// joinsSurrogates reports whether left ends in a high surrogate and right
// starts with a low one, so that together they form a single character.
func joinsSurrogates[L, R []byte | string](left L, right R) bool {
	n := len(left)
	return n >= 3 && len(right) >= 3 && left[n-3] == 0xED && right[0] == 0xED &&
		left[n-2] >= 0xA0 && left[n-2] < 0xB0 && right[1] >= 0xB0
}

// appendText appends s to dst, merging a surrogate pair split between them.
func appendText(dst []byte, s string) []byte {
	if !joinsSurrogates(dst, s) {
		return append(dst, s...)
	}
	high, _ := decodeRune(string(dst[len(dst)-3:]))
	low, _ := decodeRune(s[:3])
	dst = utf8.AppendRune(dst[:len(dst)-3], utf16.DecodeRune(high, low))
	return append(dst, s[3:]...)
}

// Concat joins strings the way JavaScript concatenation does: a surrogate pair
// split across a boundary becomes one character.
func Concat(parts ...string) string {
	last := ""
	for _, part := range parts {
		if joinsSurrogates(last, part) {
			var joined []byte
			for _, part := range parts {
				joined = appendText(joined, part)
			}
			return string(joined)
		}
		if part != "" {
			last = part
		}
	}
	return strings.Join(parts, "")
}

// SpreadString returns the elements yielded by the JavaScript string iterator.
func SpreadString(s string) *Array {
	out := NewArray()
	for s != "" {
		_, n := decodeRune(s)
		out.Append(s[:n])
		s = s[n:]
	}
	return out
}

// UTF16Len is the JavaScript length of s.
func UTF16Len(s string) int { return utf16Len(s) }

func utf16Len[T []byte | string](s T) int {
	n := 0
	for i := range len(s) {
		// Every lead byte is one unit; a four-byte lead is two.
		if s[i]&0xC0 != 0x80 {
			n++
		}
		if s[i] >= 0xF0 {
			n++
		}
	}
	return n
}

// cutUTF16 returns the byte and code unit length of the shortest prefix of s
// that has at least maxUnits units and does not end inside a character.
func cutUTF16[T []byte | string](s T, maxUnits int) (bytes, units int) {
	for bytes < len(s) && units < maxUnits {
		size := 1
		switch b := s[bytes]; {
		case b < 0x80:
		case b < 0xE0:
			size = 2
		case b < 0xF0:
			size = 3
		default:
			size = 4
		}
		if size > len(s)-bytes {
			size = 1 // truncated character
		}
		bytes += size
		units++
		if size == 4 {
			units++
		}
	}
	return bytes, units
}

// CutUTF16 splits s after maxUnits code units, or one more when that would
// separate a surrogate pair. It costs time proportional to head only.
func CutUTF16(s string, maxUnits int) (head, rest string) {
	if len(s) <= maxUnits {
		return s, ""
	}
	end, _ := cutUTF16(s, maxUnits)
	return s[:end], s[end:]
}

// SliceEndOutsideSurrogatePair returns the code unit index at which a slice of
// up to maxUnits units starting at offset should end. To walk a long string,
// [CutUTF16] avoids rescanning from the start.
func SliceEndOutsideSurrogatePair(text string, offset, maxUnits int) int {
	_, units := cutUTF16(text, offset+maxUnits)
	return units
}

// Slice is String.prototype.slice: indexes are code units and negative ones
// count from the end. Cutting through a pair leaves a lone surrogate.
func Slice(s string, start, end int) string {
	if start < 0 || end < 0 {
		n := UTF16Len(s)
		if start < 0 {
			start = max(start+n, 0)
		}
		if end < 0 {
			end = max(end+n, 0)
		}
	}
	if start >= end {
		return ""
	}
	from, units := cutUTF16(s, start)
	if from == len(s) && units <= start {
		return ""
	}
	var lead string
	if units > start {
		r, _ := decodeRune(s[from-4:])
		_, low := utf16.EncodeRune(r)
		lead = string(appendSurrogate(nil, low))
	}
	size, taken := cutUTF16(s[from:], end-units)
	if units+taken <= end {
		return lead + s[from:from+size]
	}
	r, _ := decodeRune(s[from+size-4:])
	high, _ := utf16.EncodeRune(r)
	return lead + s[from:from+size-4] + string(appendSurrogate(nil, high))
}

// IndexOf is String.prototype.indexOf in code units, or -1.
func IndexOf(s, substr string, from int) int {
	from = max(from, 0)
	if substr == "" {
		return min(from, UTF16Len(s))
	}
	if first, _ := decodeRune(substr); !isLowSurrogate(first) && !joinsSurrogates(substr, "\xED\xB0\x80") {
		start, units := cutUTF16(s, from)
		if at := strings.Index(s[start:], substr); at >= 0 {
			return units + UTF16Len(s[start:start+at])
		}
		return -1
	}
	// A lone surrogate also matches half of a pair in s.
	units, wanted := UTF16Units(s), UTF16Units(substr)
	for i := from; i+len(wanted) <= len(units); i++ {
		if slices.Equal(units[i:i+len(wanted)], wanted) {
			return i
		}
	}
	return -1
}

// Compare orders strings by UTF-16 code unit, as the JavaScript < operator and
// default sort do. This differs from byte order above U+FFFF.
func Compare(a, b string) int {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	if i == len(a) || i == len(b) {
		return cmp.Compare(len(a), len(b))
	}
	for i > 0 && a[i]&0xC0 == 0x80 && b[i]&0xC0 == 0x80 {
		i--
	}
	left, _ := decodeRune(a[i:])
	right, _ := decodeRune(b[i:])
	if left <= 0xFFFF && right <= 0xFFFF {
		return cmp.Compare(left, right)
	}
	return slices.Compare(UTF16Units(a[i:]), UTF16Units(b[i:]))
}

// UTF16Units returns the code units of s.
func UTF16Units(s string) []uint16 {
	units := make([]uint16, 0, len(s))
	for len(s) > 0 {
		r, size := decodeRune(s)
		if r > 0xFFFF {
			high, low := utf16.EncodeRune(r)
			units = append(units, uint16(high), uint16(low))
		} else {
			units = append(units, uint16(r))
		}
		s = s[size:]
	}
	return units
}

// FromUTF16 is the inverse of [UTF16Units].
func FromUTF16(units []uint16) string {
	text := make([]byte, 0, len(units))
	for i := 0; i < len(units); i++ {
		r := rune(units[i])
		switch {
		case isHighSurrogate(r) && i+1 < len(units) && isLowSurrogate(rune(units[i+1])):
			i++
			text = utf8.AppendRune(text, utf16.DecodeRune(r, rune(units[i])))
		case isHighSurrogate(r) || isLowSurrogate(r):
			text = appendSurrogate(text, r)
		default:
			text = utf8.AppendRune(text, r)
		}
	}
	return string(text)
}

// ToWellFormed replaces every lone surrogate with U+FFFD, which is what
// JavaScript's TextEncoder writes. The byte length does not change. Bytes that
// are not part of any character are left alone.
func ToWellFormed(s string) string {
	var out []byte
	for i := 0; ; {
		next := strings.IndexByte(s[i:], 0xED)
		if next < 0 {
			break
		}
		if i += next; surrogateAt(s, i) {
			if out == nil {
				out = []byte(s)
			}
			copy(out[i:], "\uFFFD")
		}
		i++
	}
	if out == nil {
		return s
	}
	return string(out)
}

// IsSpace reports whether r is JavaScript white space or a line terminator,
// the set removed by [Trim] and matched by \s.
func IsSpace(r rune) bool {
	switch {
	case r >= '\t' && r <= '\r', r == ' ', r == 0xA0, r == 0x1680, r >= 0x2000 && r <= 0x200A,
		r == 0x2028, r == 0x2029, r == 0x202F, r == 0x205F, r == 0x3000, r == 0xFEFF:
		return true
	}
	return false
}

// Trim is String.prototype.trim.
func Trim(s string) string { return strings.TrimFunc(s, IsSpace) }

// appendUnit appends one UTF-16 code unit to dst, merging surrogate pairs.
func appendUnit(dst []byte, unit rune) []byte {
	if unit < highSurrogateMin || unit > surrogateMax {
		return utf8.AppendRune(dst, unit)
	}
	var encoded [3]byte
	return appendText(dst, string(appendSurrogate(encoded[:0], unit)))
}
