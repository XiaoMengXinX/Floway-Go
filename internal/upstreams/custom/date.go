package custom

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Date.parse first consumes an ISO date prefix. Once a time starts with T,
// a malformed time cannot be reinterpreted as a legacy date.
var isoPrefix = regexp.MustCompile(`^([0-9]{4}|[+-][0-9]{6})(?:-([0-9]{2})(?:-([0-9]{2}))?)?`)
var isoClock = regexp.MustCompile(`^[Tt]([0-9]{2}):([0-9]{2})(?::([0-9]{2})(?:\.([0-9]+))?)?(?:[Zz]|([+-])([0-9]{2}):?([0-9]{2}))?$`)

func digits(s string) int {
	s = strings.TrimLeft(s, "0")
	n, _ := strconv.Atoi(s[:min(9, len(s))])
	return n
}

func fraction(s string) int {
	if len(s) < 3 {
		return digits(s) * int(math.Pow10(3-len(s)))
	}
	return digits(s) / int(math.Pow10(min(len(s), 9)-3))
}

type dateParts struct {
	year, month, day int
	clock            [4]int
	offset           int
	useLocal         bool
}

func (p dateParts) seconds() (int64, bool) {
	h, m, s, ms := p.clock[0], p.clock[1], p.clock[2], p.clock[3]
	if p.month < 1 || p.month > 12 || p.day < 1 || p.day > 31 || h > 24 || m > 59 || s > 59 || ms > 999 || h == 24 && m+s+ms != 0 {
		return 0, false
	}
	// time.Date also carries excess days forward.
	wall := time.Date(p.year, time.Month(p.month), p.day, h, m, s, ms*1e6, time.UTC)
	if p.useLocal {
		// Date.parse uses the pre-transition offset for gaps and repeated local times.
		local := time.Date(p.year, time.Month(p.month), p.day, h, m, s, ms*1e6, time.Local)
		_, p.offset = local.Zone()
		if start, _ := local.ZoneBounds(); !start.IsZero() {
			_, before := start.Add(-time.Second).Zone()
			if wall.Unix() < start.Unix()+int64(max(before, p.offset)) {
				p.offset = before
			}
		}
	}
	const lastSecond = 8640000000000
	sec := wall.Unix() - int64(p.offset)
	return sec, sec >= -lastSecond && (sec < lastSecond || sec == lastSecond && ms == 0)
}

func startsWithDigit(text string) bool { return text != "" && text[0] >= '0' && text[0] <= '9' }

func parseCreatedAt(text string) (int64, bool) {
	var date []int
	if m := isoPrefix.FindStringSubmatch(text); m != nil && m[1] != "-000000" && !startsWithDigit(text[len(m[1]):]) {
		year, _ := strconv.Atoi(m[1])
		date = append(date, year)
		text = text[len(m[1]):]
		for i, maxValue := range []int{12, 31} {
			n := digits(m[i+2])
			if n < 1 || n > maxValue || len(text) > 3 && startsWithDigit(text[3:]) {
				break
			}
			date = append(date, n)
			text = text[3:]
		}
		if text == "" || text[0] == 'T' || text[0] == 't' {
			date = append(date, 1, 1)
			p := dateParts{year: year, month: date[1], day: date[2]}
			if text != "" {
				v := isoClock.FindStringSubmatch(text)
				if v == nil || digits(v[6]) > 23 || digits(v[7]) > 59 {
					return 0, false
				}
				p.clock = [4]int{digits(v[1]), digits(v[2]), digits(v[3]), fraction(v[4])}
				if p.clock[0] == 24 && strings.Trim(v[4], "0") != "" {
					return 0, false
				}
				p.offset = digits(v[6])*3600 + digits(v[7])*60
				if v[5] == "-" {
					p.offset = -p.offset
				}
				p.useLocal = v[5] == "" && !strings.HasSuffix(text, "Z") && !strings.HasSuffix(text, "z")
			}
			return p.seconds()
		}
		text = strings.TrimPrefix(text, "-")
	}
	return legacyDate(text, date)
}

var monthNames = map[string]int{"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6, "jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12}
var zoneHours = map[string]int{"ut": 0, "utc": 0, "z": 0, "gmt": 0, "est": -5, "edt": -4, "cst": -6, "cdt": -5, "mst": -7, "mdt": -6, "pst": -8, "pdt": -7}

type dateToken struct {
	kind rune
	text string
}

func tokenKind(r rune) rune {
	switch {
	case r >= '0' && r <= '9':
		return '0'
	case jsonx.IsSpace(r) && r != '\u2028' && r != '\u2029':
		return ' '
	case r >= 'A':
		return 'w'
	}
	return r
}

func nextToken(text string) (dateToken, string) {
	if text == "" {
		return dateToken{}, ""
	}
	r, n := utf8.DecodeRuneInString(text)
	kind := tokenKind(r)
	switch kind {
	case '(':
		depth := 1
		for n < len(text) && depth > 0 {
			switch text[n] {
			case '(':
				depth++
			case ')':
				depth--
			}
			n++
		}
	case 'w', '0', ' ':
		for n < len(text) {
			r, size := utf8.DecodeRuneInString(text[n:])
			if tokenKind(r) != kind {
				break
			}
			n += size
		}
	}
	return dateToken{kind, text[:n]}, text[n:]
}

func legacyDate(text string, date []int) (int64, bool) {
	var p dateParts
	seen := len(date) > 0
	var clock []int
	var month, sign, zoneHour, zoneMinute int
	hasZone := false
	var meridiem string
	for text != "" {
		token, rest := nextToken(text)
		text = rest
		switch token.kind {
		case '0':
			seen = true
			n := digits(token.text)
			if after, ok := strings.CutPrefix(text, ":"); ok {
				text = after
				if more, doubled := strings.CutPrefix(text, ":"); doubled {
					if len(clock) != 0 {
						return 0, false
					}
					clock = append(clock, n, 0)
					text = more
				} else {
					if len(clock) == 4 {
						return 0, false
					}
					clock = append(clock, n)
					text = strings.TrimPrefix(text, ".")
				}
				continue
			}
			fitsClock := (len(clock) == 1 || len(clock) == 2) && n <= 59 || len(clock) == 3 && n <= 999
			after, dot := strings.CutPrefix(text, ".")
			text = after
			switch {
			case dot && fitsClock:
				part, tail := nextToken(text)
				if part.kind != '0' || len(clock) == 3 {
					return 0, false
				}
				text = tail
				clock = append(clock, n, fraction(part.text))
			case zoneMinute < 0 && n <= 59:
				zoneMinute = n
				continue
			case fitsClock:
				next, _ := nextToken(text)
				if text != "" && next.kind != ' ' && next.kind != '+' && next.kind != '-' && !strings.EqualFold(next.text, "z") {
					return 0, false
				}
				clock = append(clock, n)
			default:
				if len(date) == 3 {
					return 0, false
				}
				date = append(date, n)
				text = strings.TrimPrefix(text, "-")
				continue
			}
			for len(clock) < 4 {
				clock = append(clock, 0)
			}
		case 'w':
			word := strings.ToLower(token.text)
			zoneOffset, known := zoneHours[word]
			if m := monthNames[word[:min(len(word), 3)]]; m != 0 {
				month = m
				text = strings.TrimPrefix(text, "-")
			} else if (word == "am" || word == "pm") && len(clock) > 0 {
				meridiem = word
			} else if known && seen {
				hasZone = true
				sign, zoneHour, zoneMinute = 1, zoneOffset, 0
				if zoneOffset < 0 {
					sign, zoneHour = -1, -zoneOffset
				}
			} else if seen || startsWithDigit(text) {
				return 0, false
			}
		case '+', '-':
			if len(clock) == 0 && (sign == 0 || zoneHour != 0 || zoneMinute != 0) {
				if seen {
					return 0, false
				}
				continue
			}
			seen = true
			hasZone = true
			sign = 1
			if token.kind == '-' {
				sign = -1
			}
			number, tail := nextToken(text)
			if number.kind != '0' {
				number.text = ""
			} else {
				text = tail
			}
			n := digits(number.text)
			switch {
			case strings.HasPrefix(text, ":"):
				zoneHour, zoneMinute = n, -1
			case len(number.text) == 1 || len(number.text) == 2:
				zoneHour, zoneMinute = n, 0
			case len(number.text) == 3 || len(number.text) == 4:
				zoneHour, zoneMinute = n/100, n%100
			default:
				return 0, false
			}
		case ')':
			if seen {
				return 0, false
			}
		}
	}
	if len(date) == 0 {
		return 0, false
	}
	date = append(date, 1, 1)
	p.year, p.month, p.day = date[0], date[1], date[2]
	if month != 0 {
		p.month, p.day = month, date[1]
		if date[0] >= 1 && date[0] <= 31 {
			p.day, p.year = date[0], date[1]
		}
	} else if date[0] >= 1 && date[0] <= 31 {
		p.month, p.day, p.year = date[0], date[1], date[2]
	}
	if p.year >= 0 && p.year < 100 {
		if p.year < 50 {
			p.year += 2000
		} else {
			p.year += 1900
		}
	}
	copy(p.clock[:], clock)
	if meridiem != "" {
		if p.clock[0] > 12 {
			return 0, false
		}
		p.clock[0] %= 12
		if meridiem == "pm" {
			p.clock[0] += 12
		}
	}
	offset := uint32(zoneHour*3600 + max(zoneMinute, 0)*60)
	if offset > math.MaxInt32 {
		return 0, false
	}
	p.offset = int(offset) * sign
	p.useLocal = !hasZone
	return p.seconds()
}
