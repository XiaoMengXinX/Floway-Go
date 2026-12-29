package weburl

import (
	"math"
	"slices"
	"strings"
	"unicode/utf8"
)

// The parameters of Punycode, RFC 3492 section 5.
const (
	punycodeBase        = 36
	punycodeTMin        = 1
	punycodeTMax        = 26
	punycodeSkew        = 38
	punycodeDamp        = 700
	punycodeInitialBias = 72
	punycodeInitialN    = 128
)

func punycodeThreshold(k, bias int) int {
	return min(max(k-bias, punycodeTMin), punycodeTMax)
}

func adaptPunycodeBias(delta, count int, first bool) int {
	if first {
		delta /= punycodeDamp
	} else {
		delta /= 2
	}
	delta += delta / count
	k := 0
	for ; delta > (punycodeBase-punycodeTMin)*punycodeTMax/2; k += punycodeBase {
		delta /= punycodeBase - punycodeTMin
	}
	return k + (punycodeBase-punycodeTMin+1)*delta/(delta+punycodeSkew)
}

// punycodeEncode encodes a label, without the xn-- prefix.
func punycodeEncode(label []rune) string {
	const digits = "abcdefghijklmnopqrstuvwxyz0123456789"
	var out strings.Builder
	for _, r := range label {
		if r < utf8.RuneSelf {
			out.WriteByte(byte(r))
		}
	}
	basic := out.Len()
	if basic > 0 {
		out.WriteByte('-')
	}
	n, delta, bias := rune(punycodeInitialN), 0, punycodeInitialBias
	for done := basic; done < len(label); n++ {
		next := rune(math.MaxInt32)
		for _, r := range label {
			if r >= n {
				next = min(next, r)
			}
		}
		delta += int(next-n) * (done + 1)
		n = next
		for _, r := range label {
			if r < n {
				delta++
			}
			if r != n {
				continue
			}
			q := delta
			for k := punycodeBase; ; k += punycodeBase {
				t := punycodeThreshold(k, bias)
				if q < t {
					break
				}
				out.WriteByte(digits[t+(q-t)%(punycodeBase-t)])
				q = (q - t) / (punycodeBase - t)
			}
			out.WriteByte(digits[q])
			bias = adaptPunycodeBias(delta, done+1, done == basic)
			delta = 0
			done++
		}
		delta++
	}
	return out.String()
}

// punycodeDecode decodes an ASCII label without its xn-- prefix.
func punycodeDecode(text string) ([]rune, bool) {
	var out []rune
	// A hyphen is a delimiter only if there are basic characters before it.
	if hyphen := strings.LastIndexByte(text, '-'); hyphen > 0 {
		out, text = []rune(text[:hyphen]), text[hyphen+1:]
	}
	n, i, bias := punycodeInitialN, 0, punycodeInitialBias
	for text != "" {
		start, weight := i, 1
		for k := punycodeBase; ; k += punycodeBase {
			if text == "" {
				return nil, false
			}
			digit, ok := punycodeDigit(text[0])
			if !ok || digit > (math.MaxInt32-i)/weight {
				return nil, false
			}
			text = text[1:]
			i += digit * weight
			t := punycodeThreshold(k, bias)
			if digit < t {
				break
			}
			if weight > math.MaxInt32/(punycodeBase-t) {
				return nil, false
			}
			weight *= punycodeBase - t
		}
		count := len(out) + 1
		bias = adaptPunycodeBias(i-start, count, start == 0)
		n += i / count
		i %= count
		if n > utf8.MaxRune || !utf8.ValidRune(rune(n)) {
			return nil, false
		}
		out = slices.Insert(out, i, rune(n))
		i++
	}
	return out, true
}

func punycodeDigit(c byte) (int, bool) {
	switch {
	case c >= 'a' && c <= 'z':
		return int(c - 'a'), true
	case isDigit(c):
		return int(c-'0') + 26, true
	}
	return 0, false
}
