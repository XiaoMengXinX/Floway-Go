package weburl

import "strings"

// Each set lists the ASCII characters that are percent-encoded in addition to
// controls and everything above "~".
const (
	controlSet      = ""
	fragmentSet     = " \"<>`"
	querySet        = " \"#<>"
	specialQuerySet = querySet + "'"
	pathSet         = querySet + "?^`{}"
	userinfoSet     = pathSet + "/:;=@[\\]|"
)

func percentEncode(s, set string) string {
	const digits = "0123456789ABCDEF"
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		if c < 0x20 || c > 0x7e || strings.IndexByte(set, c) >= 0 {
			b.Write([]byte{'%', digits[c>>4], digits[c&15]})
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func percentDecode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			high, ok1 := digitValue(s[i+1], 16)
			low, ok2 := digitValue(s[i+2], 16)
			if ok1 && ok2 {
				b.WriteByte(byte(high<<4 | low))
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func digitValue(c byte, base uint64) (uint64, bool) {
	value := base
	switch {
	case isDigit(c):
		value = uint64(c - '0')
	case c|0x20 >= 'a' && c|0x20 <= 'f':
		value = uint64(c|0x20-'a') + 10
	}
	return value, value < base
}
