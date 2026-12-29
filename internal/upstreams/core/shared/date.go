package shared

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// ParseDate applies the same ISO and legacy date grammar as gateway/websearch
// to account timestamps and catalog modification times.
func ParseDate(text string) (time.Time, bool) {
	return ParseDateIn(text, time.Local)
}

// ParseDateIn is ParseDate with an explicit location for zone-less dates.
func ParseDateIn(text string, local *time.Location) (time.Time, bool) {
	ms, ok := parseDateMS(text, local)
	return time.UnixMilli(ms).UTC(), ok
}

var isoTime = regexp.MustCompile(`^[Tt](\d\d):(\d\d)(?::(\d\d)(?:\.(\d+))?)?(?:[Zz]|([+-])(\d\d):?(\d\d))?$`)

func digits(s string) int {
	s = strings.TrimLeft(s, "0")
	n, _ := strconv.Atoi(s[:min(len(s), 9)])
	return n
}

func fraction(s string) int {
	n := digits(s)
	if len(s) < 3 {
		return n * int(math.Pow10(3-len(s)))
	}
	return n / int(math.Pow10(min(len(s), 9)-3))
}

func dateMillis(y, m, d int, clock [4]int, offset int, useLocal bool, local *time.Location) (int64, bool) {
	h, minute, s, ms := clock[0], clock[1], clock[2], clock[3]
	if m < 1 || m > 12 || d < 1 || d > 31 || h > 24 || minute > 59 || s > 59 || ms > 999 || h == 24 && minute+s+ms != 0 {
		return 0, false
	}
	// Check seconds before multiplying: legacy years can have nine digits.
	const limit = 8640000000000
	var seconds int64
	if useLocal {
		if local == nil {
			local = time.Local
		}
		seconds = time.Date(y, time.Month(m), d, h, minute, s, 0, local).Unix()
	} else {
		seconds = time.Date(y, time.Month(m), d, h, minute, s, 0, time.UTC).Unix() - int64(offset)
	}
	if seconds < -limit || seconds > limit || seconds == limit && ms != 0 {
		return 0, false
	}
	return seconds*1000 + int64(ms), true
}

// Retain the ISO date prefix when the rest of a date requires legacy parsing.
func parseDateMS(s string, local *time.Location) (int64, bool) {
	var date []int
	sign := 1
	yearDigits := 4
	start := 0
	if strings.HasPrefix(s, "+") || strings.HasPrefix(s, "-") {
		start = 1
		yearDigits = 6
		if s[0] == '-' {
			sign = -1
		}
	}
	year, rest := takeDigits(s[start:])
	if len(year) == yearDigits {
		if sign < 0 && digits(year) == 0 {
			return legacyDate(rest, nil, local)
		}
		date = append(date, sign*digits(year))
		s = rest
		for _, limit := range []int{12, 31} {
			if !strings.HasPrefix(s, "-") {
				break
			}
			part, tail := takeDigits(s[1:])
			s = s[1:]
			n := digits(part)
			if len(part) != 2 || n < 1 || n > limit {
				break
			}
			date = append(date, n)
			s = tail
		}
		if s == "" || s[0] == 'T' || s[0] == 't' {
			for len(date) < 3 {
				date = append(date, 1)
			}
			var clock [4]int
			offset := 0
			useLocal := false
			if s != "" {
				parts := isoTime.FindStringSubmatch(s)
				if parts == nil {
					return 0, false
				}
				clock = [4]int{digits(parts[1]), digits(parts[2]), digits(parts[3]), fraction(parts[4])}
				hours, minutes := digits(parts[6]), digits(parts[7])
				if hours > 23 || minutes > 59 || clock[0] == 24 && digits(parts[4]) != 0 {
					return 0, false
				}
				offset = hours*3600 + minutes*60
				if parts[5] == "-" {
					offset = -offset
				}
				useLocal = parts[5] == "" && !strings.HasSuffix(s, "Z") && !strings.HasSuffix(s, "z")
			}
			return dateMillis(date[0], date[1], date[2], clock, offset, useLocal, local)
		}
	}
	return legacyDate(s, date, local)
}

func takeDigits(s string) (string, string) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return s[:i], s[i:]
}

type dateToken struct {
	kind byte
	text string
}

func dateChar(r rune) byte {
	switch {
	case r >= '0' && r <= '9':
		return 'n'
	case r != '\u2028' && r != '\u2029' && j.IsSpace(r):
		return ' '
	case r >= 'A':
		return 'w'
	}
	return byte(r)
}

func nextToken(s string) (dateToken, string) {
	if s == "" {
		return dateToken{}, ""
	}
	r, size := utf8.DecodeRuneInString(s)
	kind := dateChar(r)
	if kind == '(' {
		depth := 1
		for size < len(s) && depth > 0 {
			switch s[size] {
			case '(':
				depth++
			case ')':
				depth--
			}
			size++
		}
	} else if kind == 'w' || kind == ' ' || kind == 'n' {
		for size < len(s) {
			r, n := utf8.DecodeRuneInString(s[size:])
			if dateChar(r) != kind {
				break
			}
			size += n
		}
	}
	return dateToken{kind, s[:size]}, s[size:]
}

var months = map[string]int{"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6, "jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12}
var zones = map[string]int{"ut": 0, "utc": 0, "z": 0, "gmt": 0, "est": -5, "edt": -4, "cst": -6, "cdt": -5, "mst": -7, "mdt": -6, "pst": -8, "pdt": -7}

func legacyDate(s string, date []int, local *time.Location) (int64, bool) {
	var clock [4]int
	pos, month := 0, 0
	meridian := ""
	seen := len(date) > 0
	var zone, needMinutes bool
	sign, hours, minutes := 1, 0, 0
	token, rest := nextToken(s)
	advance := func() { token, rest = nextToken(rest) }
	consume := func(kind byte) bool {
		if token.kind != kind {
			return false
		}
		advance()
		return true
	}
	for token.text != "" {
		t := token
		advance()
		switch t.kind {
		case 'n':
			seen = true
			n := digits(t.text)
			if consume(':') {
				if pos == 4 {
					return 0, false
				}
				clock[pos] = n
				pos++
				if consume(':') {
					if pos != 1 {
						return 0, false
					}
					pos++
				} else {
					consume('.')
				}
				continue
			}
			canTime := (pos == 1 || pos == 2) && n <= 59 || pos == 3 && n <= 999
			if consume('.') && canTime {
				if token.kind != 'n' || pos == 3 {
					return 0, false
				}
				clock[pos], clock[pos+1] = n, fraction(token.text)
				advance()
				pos = 4
			} else if needMinutes && n <= 59 {
				minutes = n
				needMinutes = false
			} else if canTime {
				clock[pos] = n
				pos = 4
				if token.text != "" && token.kind != ' ' && token.kind != '+' && token.kind != '-' && token.text != "z" && token.text != "Z" {
					return 0, false
				}
			} else {
				if len(date) >= 3 {
					return 0, false
				}
				date = append(date, n)
				consume('-')
			}
		case 'w':
			word := strings.ToLower(t.text)
			m := months[word[:min(3, len(word))]]
			z, known := zones[word]
			switch {
			case (word == "am" || word == "pm") && pos > 0:
				meridian = word
			case m != 0:
				month = m
				consume('-')
			case known && seen:
				zone = true
				hours = z
				minutes = 0
				sign = 1
				needMinutes = false
			case seen || token.kind == 'n':
				return 0, false
			}
		case '+', '-':
			if pos == 0 && !(zone && hours == 0 && minutes == 0) {
				if seen {
					return 0, false
				}
				continue
			}
			seen = true
			zone = true
			sign = 1
			if t.kind == '-' {
				sign = -1
			}
			raw := ""
			if token.kind == 'n' {
				raw = token.text
				advance()
			}
			hours, minutes = digits(raw), 0
			needMinutes = token.kind == ':'
			if !needMinutes {
				if len(raw) == 0 || len(raw) > 4 {
					return 0, false
				}
				if len(raw) > 2 {
					hours, minutes = hours/100, hours%100
				}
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
	for len(date) < 3 {
		date = append(date, 1)
	}
	year, day := date[0], date[1]
	if month == 0 {
		if year >= 1 && year <= 31 {
			month, year = year, date[2]
		} else {
			month, day = date[1], date[2]
		}
	} else if year >= 1 && year <= 31 {
		year, day = day, year
	}
	if year >= 0 && year <= 49 {
		year += 2000
	} else if year >= 50 && year <= 99 {
		year += 1900
	}
	if meridian != "" {
		if clock[0] > 12 {
			return 0, false
		}
		clock[0] %= 12
		if meridian == "pm" {
			clock[0] += 12
		}
	}
	if hours < 0 {
		sign = -1
		hours = -hours
	}
	offset := uint32(hours*3600 + minutes*60)
	if offset > math.MaxInt32 {
		return 0, false
	}
	return dateMillis(year, month, day, clock, sign*int(offset), !zone, local)
}
