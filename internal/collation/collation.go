// Package collation orders text for people, as JavaScript's Intl.Collator and
// String.prototype.localeCompare do for the locale "en": by letters first, then
// accents, then case, with lower case first. Punctuation counts.
//
// The order is that of the CLDR 49 root locale (Unicode 18), which ICU 79 uses.
package collation

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Compare returns -1, 0 or 1. Different strings can be equal, such as two
// encodings of the same accented letter.
func Compare(a, b string) int { return compare(a, b, false) }

// CompareNumeric is [Compare] with runs of decimal digits compared by the number
// they denote, as with the collator option numeric.
func CompareNumeric(a, b string) int { return compare(a, b, true) }

// CompareWith applies the collator sensitivity option: "base" ignores accents
// and case, "accent" ignores case, "case" ignores accents, and "variant" (or
// any other value) compares all levels.
func CompareWith(a, b string, numeric bool, sensitivity string) int {
	if a == b {
		return 0
	}
	if sensitivity == "case" {
		a, b = stripMarks(a), stripMarks(b)
	}
	x, y := keyOf(a, numeric), keyOf(b, numeric)
	if result := slices.Compare(x.primary, y.primary); result != 0 || sensitivity == "base" {
		return result
	}
	if sensitivity == "case" {
		return strings.Compare(caseKey(a), caseKey(b))
	}
	if result := slices.Compare(x.secondary, y.secondary); result != 0 || sensitivity == "accent" {
		return result
	}
	return slices.Compare(x.tertiary, y.tertiary)
}

func caseKey(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsUpper(r) || unicode.IsTitle(r) {
			return '1'
		}
		if unicode.IsLower(r) {
			return '0'
		}
		return -1
	}, norm.NFKD.String(s))
}

func stripMarks(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, norm.NFD.String(s))
}

func compare(a, b string, numeric bool) int { return CompareWith(a, b, numeric, "variant") }

// key holds the non-zero weights of a text, level by level.
type key struct {
	primary             []uint32
	secondary, tertiary []uint16
}

func (k *key) add(elements []element) {
	for _, e := range elements {
		if e.primary != 0 {
			k.primary = append(k.primary, e.primary)
		}
		if e.secondary != 0 {
			k.secondary = append(k.secondary, e.secondary)
		}
		if e.tertiary != 0 {
			k.tertiary = append(k.tertiary, e.tertiary)
		}
	}
}

func keyOf(s string, numeric bool) key {
	var k key
	t := root()
	text := t.normalize(s)
	for i := 0; i < len(text); {
		if _, ok := t.digit(text[i]); ok && numeric {
			var digits []uint32
			for ; i < len(text); i++ {
				digit, ok := t.digit(text[i])
				if !ok {
					break
				}
				digits = append(digits, digit)
			}
			k.addNumber(digits)
			continue
		}
		elements, n := t.match(text[i:])
		k.add(elements)
		i += n
	}
	return k
}

// maxSegment is the number of digits that ICU compares as one number.
const maxSegment = 254

// addNumber adds primary weights that sort by magnitude: a lead weight below all
// digits, the number of digits and the digits.
func (k *key) addNumber(digits []uint32) {
	for len(digits) > 0 {
		for len(digits) > 1 && digits[0] == 0 {
			digits = digits[1:]
		}
		segment := digits[:min(len(digits), maxSegment)]
		digits = digits[len(segment):]
		k.primary = append(k.primary, numberPrimary, uint32(len(segment)))
		k.primary = append(k.primary, segment...)
		k.secondary = append(k.secondary, commonSecondary)
		k.tertiary = append(k.tertiary, commonTertiary)
	}
}

// decode returns the code points of s, including lone surrogates.
func decode(s string) []rune {
	text := make([]rune, 0, len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 && i+2 < len(s) && s[i] == 0xED {
			r, size = 0xD000|rune(s[i+1]&0x3F)<<6|rune(s[i+2]&0x3F), 3
		}
		text = append(text, r)
		i += size
	}
	return text
}
