package jsonx

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Unicode 18 additions to Go's Unicode 17 tables, from Node's toLowerCase,
// Cased and Case_Ignorable properties.
func lowerRune(r rune) rune {
	switch r {
	case 0xa7dd:
		return 0x0277
	case 0xa7e2:
		return 0x027c
	case 0xab6c, 0xab6d:
		return r - 0x21
	case 0x1df40, 0x1df48, 0x1df4a, 0x1df4d, 0x1df51, 0x1df68, 0x1df6a, 0x1df6c,
		0x1df6e, 0x1df72, 0x1df74, 0x1df76, 0x1df78, 0x1df7a, 0x1df7c, 0x1df7e:
		return r + 1
	}
	return unicode.ToLower(r)
}

var cased18 = &unicode.RangeTable{
	R16: []unicode.Range16{
		{0x0558, 0x0558, 1}, {0x058b, 0x058c, 1}, {0x209d, 0x209f, 1},
		{0xa7dd, 0xa7dd, 1}, {0xa7e2, 0xa7e2, 1}, {0xab6c, 0xab6d, 1},
	},
	R32: []unicode.Range32{
		{0x107bb, 0x107bf, 1}, {0x1d6a6, 0x1d6a6, 1}, {0x1df1f, 0x1df24, 1},
		{0x1df2b, 0x1df7f, 1}, {0x1df90, 0x1df96, 1}, {0x1dfcd, 0x1dfff, 1},
	},
}

var caseIgnorable18 = &unicode.RangeTable{
	R16: []unicode.Range16{
		{0x0558, 0x0558, 1}, {0x058b, 0x058c, 1}, {0x05c8, 0x05c9, 1}, {0x0b53, 0x0b54, 1},
		{0x1ade, 0x1adf, 1}, {0x1aec, 0x1af0, 1}, {0x208f, 0x208f, 1}, {0x209d, 0x209f, 1},
	},
	R32: []unicode.Range32{
		{0x107bb, 0x107bf, 1}, {0x10ec9, 0x10ecf, 1}, {0x10ef0, 0x10ef9, 1},
		{0x11df0, 0x11df0, 1}, {0x1d127, 0x1d128, 1}, {0x1d25b, 0x1d25c, 1}, {0x1dfcd, 0x1dfff, 1},
	},
}

// LowerCase implements JavaScript String.prototype.toLowerCase.
// Final_Sigma looks past arbitrarily long runs of Case_Ignorable.
func LowerCase(name string) string {
	var out strings.Builder
	start := 0
	hasSigma := strings.ContainsRune(name, 'Σ')
	precededByCased := false
	for i, r := range name {
		lower := lowerRune(r)
		if r == 'Σ' && precededByCased && !followedByCased(name[i+len("Σ"):]) {
			lower = 'ς'
		}
		if hasSigma && !caseIgnorable(r) {
			precededByCased = cased(r)
		}
		if lower == r {
			continue
		}
		out.WriteString(name[start:i])
		out.WriteRune(lower)
		if r == 'İ' {
			out.WriteRune('\u0307')
		}
		start = i + utf8.RuneLen(r)
	}
	if start == 0 {
		return name
	}
	out.WriteString(name[start:])
	return out.String()
}

func followedByCased(text string) bool {
	for _, r := range text {
		if !caseIgnorable(r) {
			return cased(r)
		}
	}
	return false
}

func cased(r rune) bool {
	return unicode.In(r, unicode.Lu, unicode.Ll, unicode.Lt, unicode.Other_Uppercase, unicode.Other_Lowercase, cased18)
}

func caseIgnorable(r rune) bool {
	// Word_Break MidLetter, MidNumLet and Single_Quote supplement the categories.
	return unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf, unicode.Lm, unicode.Sk, caseIgnorable18) ||
		strings.ContainsRune("'.:\u00b7\u0387\u055f\u05f4\u2018\u2019\u2024\u2027\ufe13\ufe52\ufe55\uff07\uff0e\uff1a", r)
}
