package weburl

import (
	"math"
	"net/netip"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	forbiddenHost   = "\x00\t\n\r #/:<>?@[\\]^|"
	forbiddenDomain = forbiddenHost + "%\x7f"
)

func parseHost(host string, special bool) (string, bool) {
	if strings.HasPrefix(host, "[") {
		return parseIPv6(host)
	}
	if !special {
		return percentEncode(host, controlSet), !strings.ContainsAny(host, forbiddenHost)
	}
	domain := percentDecode(host)
	if !utf8.ValidString(domain) {
		return "", false // U+FFFD, which would replace the bytes, is not allowed
	}
	ascii, ok := domainToASCII(domain)
	if !ok || ascii == "" || strings.ContainsAny(ascii, forbiddenDomain) ||
		strings.ContainsFunc(ascii, func(r rune) bool { return r < ' ' }) {
		return "", false
	}
	if endsInNumber(ascii) {
		return parseIPv4(ascii)
	}
	return ascii, true
}

func endsInNumber(host string) bool {
	host = strings.TrimSuffix(host, ".")
	last := host[strings.LastIndexByte(host, '.')+1:]
	if last != "" && strings.Trim(last, "0123456789") == "" {
		return true
	}
	_, ok := parseIPv4Number(last)
	return ok
}

func parseIPv4(host string) (string, bool) {
	parts := strings.Split(strings.TrimSuffix(host, "."), ".")
	if len(parts) > 4 {
		return "", false
	}
	var address uint64
	for i, part := range parts {
		number, ok := parseIPv4Number(part)
		if !ok {
			return "", false
		}
		if i < len(parts)-1 {
			if number > math.MaxUint8 {
				return "", false
			}
			address |= number << (8 * (3 - i))
			continue
		}
		if number >= 1<<(8*(5-len(parts))) {
			return "", false
		}
		address |= number
	}
	return netip.AddrFrom4([4]byte{byte(address >> 24), byte(address >> 16), byte(address >> 8), byte(address)}).String(), true
}

// parseIPv4Number parses a decimal, 0x or 0 prefixed number. Values beyond 32
// bits are all reported as the same too large number.
func parseIPv4Number(s string) (uint64, bool) {
	if s == "" {
		return 0, false
	}
	base := uint64(10)
	if len(s) >= 2 && s[0] == '0' {
		if s[1]|0x20 == 'x' {
			base, s = 16, s[2:]
		} else {
			base, s = 8, s[1:]
		}
	}
	var number uint64
	for i := range len(s) {
		digit, ok := digitValue(s[i], base)
		if !ok {
			return 0, false
		}
		number = min(number*base+digit, 1<<32)
	}
	return number, true
}

func parseIPv6(host string) (string, bool) {
	text, closed := strings.CutSuffix(host[1:], "]")
	address, err := netip.ParseAddr(text)
	if !closed || err != nil || !address.Is6() || address.Zone() != "" {
		return "", false
	}
	bytes := address.As16()
	var pieces [8]uint16
	for i := range pieces {
		pieces[i] = uint16(bytes[2*i])<<8 | uint16(bytes[2*i+1])
	}
	start, length := longestZeroRun(pieces)
	var b strings.Builder
	b.WriteByte('[')
	for i := 0; i < len(pieces); i++ {
		if i == start {
			b.WriteString("::")
			i += length - 1
			continue
		}
		if i > 0 && i != start+length {
			b.WriteByte(':')
		}
		b.WriteString(strconv.FormatUint(uint64(pieces[i]), 16))
	}
	b.WriteByte(']')
	return b.String(), true
}

// longestZeroRun finds the first longest run of at least two zero pieces. Start
// is out of range if there is none.
func longestZeroRun(pieces [8]uint16) (start, length int) {
	start, length = -2, 1
	for i := 0; i < len(pieces); i++ {
		end := i
		for end < len(pieces) && pieces[end] == 0 {
			end++
		}
		if end-i > length {
			start, length = i, end-i
		}
		i = end
	}
	return start, length
}
